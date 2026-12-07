package serviceprovider

import (
	"fmt"
	"os"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
)

func TestCacheFolderAccess(ctx basecontext.ApiContext) error {
	cfg := config.Get()
	if !cfg.IsApi() {
		ctx.LogInfof("Not in API mode, skipping cache folder access test")
		return nil
	}
	cacheFolder, err := cfg.CatalogCacheFolder()
	if err != nil {
		return err
	}

	return probeFolderWritable(cacheFolder)
}

// probeFolderWritable proves a file can be created in, and removed from, folder.
//
// Every call uses a file name of its own. The probe runs before each catalog create, so
// concurrent creates are the normal case, and a single shared name made them race: both
// touched it, the first removed it, and the second failed with "No such file or directory"
// on an access test that had actually passed.
func probeFolderWritable(folder string) error {
	probe, err := os.CreateTemp(folder, "test_cache_access-*.txt")
	if err != nil {
		return fmt.Errorf("Error creating test file in cache folder: %v", err)
	}

	name := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("Error creating test file in cache folder: %v", err)
	}

	if err := os.Remove(name); err != nil {
		return fmt.Errorf("Error removing test file in cache folder: %v", err)
	}

	return nil
}
