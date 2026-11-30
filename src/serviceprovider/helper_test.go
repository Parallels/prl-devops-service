package serviceprovider

import (
	"os"
	"sync"
	"testing"
)

// The probe runs before every catalog create, so overlapping calls are normal. They used
// to share one file name and fail each other.
func TestProbeFolderWritableIsSafeUnderConcurrency(t *testing.T) {
	folder := t.TempDir()

	const callers = 64
	errs := make(chan error, callers)
	start := make(chan struct{})

	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- probeFolderWritable(folder)
		}()
	}

	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent probe failed: %v", err)
		}
	}

	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("the probe left %d file(s) behind", len(entries))
	}
}

func TestProbeFolderWritableReportsAnUnusableFolder(t *testing.T) {
	if err := probeFolderWritable(t.TempDir() + "/does-not-exist"); err == nil {
		t.Fatal("a folder that does not exist must fail the access test")
	}
}
