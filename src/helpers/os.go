package helpers

import (
	"bytes"
	"context"
	"crypto/md5"  // #nosec G501 This is not a cryptographic function, it is used to calculate a file checksum
	"crypto/sha1" // #nosec G505 This is not a cryptographic function, it is used to calculate a file checksum
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/briandowns/spinner"
)

var GlobalSpinner = spinner.New(spinner.CharSets[9], 500*time.Millisecond)

type Command struct {
	Command          string
	WorkingDirectory string
	Args             []string
}

const ExecutionTimeout = 3 * time.Minute

// CommandObservation describes one finished command execution. It contains the
// full command, so observers must only forward anonymous, fixed-vocabulary
// fields (see telemetry.ObserveCommand).
type CommandObservation struct {
	Command  Command
	Duration time.Duration
	ExitCode int
	TimedOut bool
	Err      error
}

var commandObserver atomic.Pointer[func(CommandObservation)]

// SetCommandObserver registers a callback invoked after every command run by
// ExecuteWithNoOutput and ExecuteWithOutput. Pass nil to clear it. It exists so
// callers such as telemetry can observe executions without helpers importing
// them (which would be an import cycle).
func SetCommandObserver(fn func(CommandObservation)) {
	if fn == nil {
		commandObserver.Store(nil)
		return
	}
	commandObserver.Store(&fn)
}

func observeCommand(command Command, start time.Time, execCtx context.Context, cmd *exec.Cmd, err error) {
	fn := commandObserver.Load()
	if fn == nil {
		return
	}
	exitCode := -1
	if cmd != nil && cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}
	(*fn)(CommandObservation{
		Command:  command,
		Duration: time.Since(start),
		ExitCode: exitCode,
		TimedOut: execCtx != nil && execCtx.Err() == context.DeadlineExceeded,
		Err:      err,
	})
}

func (c *Command) String() string {
	return fmt.Sprintf("%s %s", c.Command, strings.Join(c.Args, " "))
}

// GetCurrentSystemUser returns the current system user across all platforms
// The result is cached and the underlying system call is only made once
var GetCurrentSystemUser = sync.OnceValues(func() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		cmd := exec.Command("whoami")
		out, err := cmd.Output()
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	case "linux":
		user, exists := os.LookupEnv("USER")
		if user != "" && !exists {
			user = "root"
		}
		return user, nil
	case "windows":
		user, exists := os.LookupEnv("USERNAME")
		if user != "" && !exists {
			user = "root"
		}
		return user, nil
	default:
		return "", fmt.Errorf("operating system %s not supported", runtime.GOOS)
	}
})

// AsUser returns a new Command configured to run as the specified user.
// If the current user is root, it prepends "sudo -u username" to the command.
// If the current user is not root, it returns the command as-is (assuming the current user matches the target).
func (c Command) AsUser(username string) Command {
	currentUser, err := GetCurrentSystemUser()
	if err != nil || currentUser == "" {
		return c
	}

	// If we're already root, use sudo -u to run as the specified user
	if currentUser == "root" {
		newCmd := Command{
			Command:          "sudo",
			WorkingDirectory: c.WorkingDirectory,
			Args:             make([]string, 0, len(c.Args)+3),
		}
		newCmd.Args = append(newCmd.Args, "-u", username, c.Command)
		newCmd.Args = append(newCmd.Args, c.Args...)
		return newCmd
	}
	return c
}

func CreateDirIfNotExist(path string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		err = os.MkdirAll(path, 0o750)
		if err != nil {
			return fmt.Errorf("failed to create directory: %v", err)
		}
	}

	return nil
}

func ExecuteWithNoOutput(ctx context.Context, command Command, timeout time.Duration) (string, error) {
	var executionContext context.Context
	var cancel context.CancelFunc
	if timeout == 0 {
		timeout = ExecutionTimeout
	}

	if ctx != nil {
		executionContext, cancel = context.WithTimeout(ctx, timeout)
	} else {
		ctx = context.TODO()
		executionContext, cancel = context.WithTimeout(ctx, timeout)
	}

	defer cancel()

	cmd := exec.CommandContext(executionContext, command.Command, command.Args...) // #nosec G204 This is not a user input, it is a helper function
	if command.WorkingDirectory != "" {
		cmd.Dir = command.WorkingDirectory
	}

	var stdOut, stdIn, stderr bytes.Buffer

	cmd.Stdout = &stdOut
	cmd.Stderr = &stderr
	cmd.Stdin = &stdIn

	start := time.Now()
	runErr := cmd.Run()
	observeCommand(command, start, executionContext, cmd, runErr)
	if err := runErr; err != nil {
		if stderr.String() != "" {
			return stdOut.String(), fmt.Errorf("%v, err: %v", stderr.String(), err.Error())
		} else {
			return stdOut.String(), fmt.Errorf("empty output, err: %v", err.Error())
		}
	}

	return stdOut.String(), nil
}

func ExecuteWithOutput(ctx context.Context, command Command, timeout time.Duration) (stdout string, stderr string, exitCode int, err error) {
	var executionContext context.Context
	var cancel context.CancelFunc
	if timeout == 0 {
		timeout = ExecutionTimeout
	}
	if ctx != nil {
		executionContext, cancel = context.WithTimeout(ctx, timeout)
	} else {
		ctx = context.TODO()
		executionContext, cancel = context.WithTimeout(ctx, timeout)
	}

	defer cancel()

	cmd := exec.CommandContext(executionContext, command.Command, command.Args...) // #nosec G204 This is not a user input, it is a helper function
	if command.WorkingDirectory != "" {
		cmd.Dir = command.WorkingDirectory
	}

	var stdOut, stdIn, stdErr bytes.Buffer

	cmd.Stdout = &stdOut
	cmd.Stderr = &stdErr
	cmd.Stdin = &stdIn

	start := time.Now()
	runErr := cmd.Run()
	observeCommand(command, start, executionContext, cmd, runErr)
	if err := runErr; err != nil {
		if stdErr.String() != "" {
			stderr = strings.TrimSuffix(stdErr.String(), "\n")
			stdout = strings.TrimSuffix(stdOut.String(), "\n")
			return stdout, stderr, cmd.ProcessState.ExitCode(), fmt.Errorf("%v, err: %v", stdErr.String(), err.Error())
		} else {
			stderr = ""
			stdout = strings.TrimSuffix(stdOut.String(), "\n")
			return stdout, stderr, cmd.ProcessState.ExitCode(), fmt.Errorf("%v, err: %v", stdErr.String(), err.Error())
		}
	}

	stderr = ""
	stdout = strings.TrimSuffix(stdOut.String(), "\n")
	return stdout, stderr, cmd.ProcessState.ExitCode(), nil
}

func ExecuteAndWatch(command Command) (stdout string, stderr string, exitCode int, err error) {
	ctx, cancel := context.WithCancel(context.TODO())
	defer cancel()

	cmd := exec.CommandContext(ctx, command.Command, command.Args...) // #nosec G204 This is not a user input, it is a helper function
	if command.WorkingDirectory != "" {
		cmd.Dir = command.WorkingDirectory
	}
	var stdOut, stdIn, stdErr bytes.Buffer

	cmd.Stdout = io.MultiWriter(os.Stdout, &stdOut)
	cmd.Stderr = io.MultiWriter(os.Stderr, &stdErr)
	cmd.Stdin = &stdIn

	if err := cmd.Start(); err != nil {
		return stdOut.String(), stdErr.String(), cmd.ProcessState.ExitCode(), err
	}

	go func() {
		<-ctx.Done()
	}()

	if err := cmd.Wait(); err != nil {
		return stdOut.String(), stdErr.String(), cmd.ProcessState.ExitCode(), err
	}

	return stdOut.String(), stdErr.String(), cmd.ProcessState.ExitCode(), err
}

func RemoveFolder(path string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}

	err := os.RemoveAll(path)
	if err != nil {
		return fmt.Errorf("failed to remove folder: %v", err)
	}

	return nil
}

func MoveFolder(source string, destination string) error {
	// if !helper.DirectoryExists(destination) {
	// 	return fmt.Errorf("destination folder does not exist")
	// }

	// if !helper.DirectoryExists(source) {
	// 	return fmt.Errorf("source folder does not exist")
	// }

	err := os.Rename(source, destination)
	if err != nil {
		return err
	}
	return nil
}

func ToHCL(m map[string]interface{}, indent int) string {
	var lines []string
	for k, v := range m {
		switch v := v.(type) {
		case string:
			lines = append(lines, fmt.Sprintf("%s = \"%s\"", k, v))
		case bool:
			lines = append(lines, fmt.Sprintf("%s = %t", k, v))
		case []string:
			lines = append(lines, fmt.Sprintf("%s = [", k))
			for idx, item := range v {
				line := strings.Repeat(" ", 2*(indent+1))
				line = fmt.Sprintf("%v\"%s\"", line, item)
				if idx >= 0 && idx < len(v)-1 {
					line = fmt.Sprintf("%s,", line)
				}
				lines = append(lines, line)
			}
			if indent > 0 {
				lines = append(lines, fmt.Sprintf("%s%s", strings.Repeat(" ", 2*(indent)), "]"))
			} else {
				lines = append(lines, "]")
			}

		case []interface{}:
			lines = append(lines, fmt.Sprintf("%s = [", k))
			for idx, item := range v {
				line := ""
				switch item := item.(type) {
				case string:
					line = fmt.Sprintf("\"%s\"", item)
				case bool:
					line = fmt.Sprintf("%t", item)
				case map[string]interface{}:
					line = ToHCL(item, indent+1)
				default:
					line = fmt.Sprintf("%v", item)
				}
				if idx >= 0 && idx < len(v)-1 {
					line = fmt.Sprintf("%s,", line)
				}
				lines = append(lines, fmt.Sprintf("%s%s", strings.Repeat(" ", 2*(indent+1)), line))
			}
			if indent > 0 {
				lines = append(lines, fmt.Sprintf("%s%s", strings.Repeat(" ", 2*(indent)), "],"))
			} else {
				lines = append(lines, "]")
			}
		case map[string]interface{}:
			lines = append(lines, fmt.Sprintf("%s = {", k))
			count := 0
			for k2, v2 := range v {
				line := strings.Repeat(" ", 2*(indent+1))
				line = fmt.Sprintf("%v%v", line, ToHCL(map[string]interface{}{k2: v2}, indent+1))
				if count >= 0 && count < len(v)-1 {
					line = fmt.Sprintf("%s,", line)
				}
				lines = append(lines, line)
				count = count + 1
			}
			if indent > 0 {
				lines = append(lines, fmt.Sprintf("%s%s", strings.Repeat(" ", 2*(indent)), "}"))
			} else {
				lines = append(lines, "}")
			}
		default:
			lines = append(lines, fmt.Sprintf("%s = %v", k, v))
		}
	}
	result := strings.Join(lines, "\n")
	result = strings.TrimSuffix(result, ",")

	return result
}

func IsDirectory(path string) (bool, error) {
	fileInfo, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	return fileInfo.IsDir(), nil
}

func GetFileChecksum(path string) (string, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	defer file.Close()

	hash := sha1.New() // #nosec G401 This is not a cryptographic function, it is used to calculate a file checksum
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}

	checksum := hex.EncodeToString(hash.Sum(nil))
	return checksum, nil
}

func GetCurrentDirectory() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}

	return dir, nil
}

func GetFileMD5Checksum(path string) (string, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	defer file.Close()

	hash := md5.New() // #nosec G401 This is not a cryptographic function, it is used to calculate a file checksum
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}

	checksum := hex.EncodeToString(hash.Sum(nil))
	return checksum, nil
}

// FileExists Checks if a file/directory exists
func FileExists(path string) bool {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return false
	}

	return true
}

// CopyDir recursively copies a directory tree, attempting to preserve permissions.
// Source directory must exist, destination directory must *not* exist.
// Symlinks are ignored and skipped.
func CopyDir(src string, dst string) (err error) {
	src = filepath.Clean(src)
	dst = filepath.Clean(dst)

	si, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !si.IsDir() {
		return fmt.Errorf("source is not a directory")
	}

	// _, err = os.Stat(dst)
	// if err != nil && !os.IsNotExist(err) {
	// 	return
	// }
	// if err == nil {
	// 	return fmt.Errorf("destination already exists")
	// }

	// err = os.MkdirAll(dst, si.Mode())
	// if err != nil {
	// 	return
	// }

	if runtime.GOOS == "darwin" {
		if FileExists(dst) {
			os.RemoveAll(dst)
		}

		// fmt.Printf("Copying folder with macos clone %s, %s\n", src, dst)
		var cmd Command
		isSameVolume, err := isSameVolume(src, dst)
		if err != nil {
			return err
		}

		if !isSameVolume {
			cmd = Command{
				Command: "cp",
				Args:    []string{"-r", src, dst},
			}
		} else {
			cmd = Command{
				Command: "cp",
				Args:    []string{"-c", "-r", src, dst},
			}
		}

		if _, err := ExecuteWithNoOutput(context.TODO(), cmd, 2*time.Hour); err != nil {
			return err
		}

		return nil
	}

	if FileExists(src) {
		err = os.MkdirAll(dst, si.Mode())
		if err != nil {
			return err
		}
	}

	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())

		if entry.IsDir() {
			err = CopyDir(srcPath, dstPath)
			if err != nil {
				return err
			}
		} else {
			// Skip symlinks.
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}

			err = CopyFile(srcPath, dstPath)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// CopyFile copies a file from src to dst. If src and dst files exist, and are
// the same, then return success. Otherise, attempt to create a hard link
// between the two files. If that fail, copy the file contents from src to dst.
func CopyFile(src, dst string) (err error) {
	sfi, err := os.Stat(src)
	if err != nil {
		return
	}
	if !sfi.Mode().IsRegular() {
		// cannot copy non-regular files (e.g., directories,
		// symlinks, devices, etc.)
		return fmt.Errorf("CopyFile: non-regular source file %s (%q)", sfi.Name(), sfi.Mode().String())
	}
	dfi, err := os.Stat(dst)
	if err != nil {
		if !os.IsNotExist(err) {
			return
		}
	} else {
		if !(dfi.Mode().IsRegular()) {
			return fmt.Errorf("CopyFile: non-regular destination file %s (%q)", dfi.Name(), dfi.Mode().String())
		}
		if os.SameFile(sfi, dfi) {
			return
		}
	}
	if runtime.GOOS == "darwin" {
		fmt.Printf("Copying with macos clone %s, %s\n", src, dst)
		cmd := Command{
			Command: "cp",
			Args:    []string{"-c", src, dst},
		}

		if _, err := ExecuteWithNoOutput(context.Background(), cmd, 2*time.Hour); err != nil {
			return err
		}

		return
	}

	// if err = os.Link(src, dst); err == nil {
	// 	return
	// }
	err = copyFileContents(src, dst)
	return
}

// copyFileContents copies the contents of the file named src to the file named
// by dst. The file will be created if it does not already exist. If the
// destination file exists, all it's contents will be replaced by the contents
// of the source file.
func copyFileContents(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return
	}
	defer func() {
		cerr := out.Close()
		if err == nil {
			err = cerr
		}
	}()
	if _, err = io.Copy(out, in); err != nil {
		return
	}
	err = out.Sync()
	return
}

func DirSize(folderPath string) (int64, error) {
	var folderSize int64

	err := filepath.Walk(folderPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			// Add file size to folder size
			folderSize += info.Size()
		}
		return nil
	})
	if err != nil {
		return -1, fmt.Errorf("failed to calculate directory size: %w", err)
	}

	// Convert size to MB
	folderSizeInMB := folderSize / (1024 * 1024)
	return folderSizeInMB, nil
}

func WaitForFileData(filePath string, minSize int64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		info, err := os.Stat(filePath)
		if err == nil {
			if info.Size() >= minSize {
				return nil
			}
		}

		// Sleep briefly before checking again
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for at least %d bytes in file %s", minSize, filePath)
}
