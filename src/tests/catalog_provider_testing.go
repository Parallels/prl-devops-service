package tests

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog"
	"github.com/Parallels/prl-devops-service/catalog/tester"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/helpers"
)

func TestCatalogProviders(ctx basecontext.ApiContext) error {
	cfg := config.Get()
	if cfg.GetKey("ARTIFACTORY_TEST_CONNECTION") != "" {
		ctx.LogInfof("Testing connection to Artifactory")
		test := tester.NewTestProvider(ctx, cfg.GetKey("ARTIFACTORY_TEST_CONNECTION"))
		err := test.Test()
		if err != nil {
			ctx.LogErrorf(err.Error())
			return err
		} else {
			ctx.LogInfof("Connection to Artifactory successful")
		}
	}

	if cfg.GetKey("AZURE_SA_TEST_CONNECTION") != "" {
		ctx.LogInfof("Testing %v", cfg.GetKey("AZURE_SA_TEST_CONNECTION"))
		ctx.LogInfof("Testing connection to Azure Storage Account")
		test := tester.NewTestProvider(ctx, cfg.GetKey("AZURE_SA_TEST_CONNECTION"))
		err := test.Test()
		if err != nil {
			ctx.LogErrorf(err.Error())
			return err
		} else {
			ctx.LogInfof("Connection to Azure Storage Account successful")
		}
	}

	if cfg.GetKey("AWS_S3_TEST_CONNECTION") != "" {
		ctx.LogInfof("Testing %v", cfg.GetKey("AWS_S3_TEST_CONNECTION"))
		ctx.LogInfof("Testing connection to AWS S3")
		test := tester.NewTestProvider(ctx, cfg.GetKey("AWS_S3_TEST_CONNECTION"))
		err := test.Test()
		if err != nil {
			ctx.LogErrorf(err.Error())
			return err
		} else {
			ctx.LogInfof("Connection to AWS S3 successful")
		}
	}

	if cfg.GetKey("MINIO_TEST_CONNECTION") != "" {
		ctx.LogInfof("Testing %v", cfg.GetKey("MINIO_TEST_CONNECTION"))
		ctx.LogInfof("Testing connection to Minio")
		test := tester.NewTestProvider(ctx, cfg.GetKey("MINIO_TEST_CONNECTION"))
		err := test.Test()
		if err != nil {
			ctx.LogErrorf(err.Error())
			return err
		} else {
			ctx.LogInfof("Connection to Minio successful")
		}
	}

	return nil
}

// localContractReporter turns a conformance run into a command result. The contract
// reports every difference rather than the first; a CLI run wants one answer.
type localContractReporter struct {
	ctx    basecontext.ApiContext
	failed bool
}

func (r *localContractReporter) Helper() {}

func (r *localContractReporter) Errorf(format string, args ...interface{}) {
	r.failed = true
	r.ctx.LogErrorf(format, args...)
}

func (r *localContractReporter) Fatalf(format string, args ...interface{}) {
	r.failed = true
	r.ctx.LogErrorf(format, args...)
}

// TestLocalCatalogProviders exercises the transport that needs nothing from the outside
// world: no bucket, no credentials, no operator configuration. The remote legs above run
// only when a deployment has said what to test; this one always runs, because what it
// checks — that a catalog folder can be pulled with its promises intact — is broken by
// ordinary changes to the catalog and stays invisible until a host fails to boot a
// machine at four in the morning.
//
// The HTTP transport is not exercised here. It needs a node to talk to, and a CLI command
// that started one would be testing a second process rather than this one; the same
// contract runs over HTTP in catalog/e2e_local_http_test.go, where the node is stood up
// in-process. What this does check about HTTP is the cheap and fatal part: that a
// connection naming a host is answered by the HTTP transport and a connection naming a
// directory by the disk one, which is the distinction that decides whether a host reads
// its own disk or somebody else's node.
func TestLocalCatalogProviders(ctx basecontext.ApiContext) error {
	root, err := os.MkdirTemp("", "catalog-provider-test-")
	if err != nil {
		return err
	}

	defer os.RemoveAll(root)

	catalogID := "provider-self-test"
	folder := filepath.Join(root, helpers.NormalizeString(catalogID))

	if err := os.MkdirAll(folder, 0750); err != nil {
		return err
	}

	const packName = "provider-self-test-amd64-1.0.0.pdpack"
	const metaName = "provider-self-test-amd64-1.0.0.meta"

	payload := []byte("catalog self test payload")
	sidecar := fmt.Sprintf(`{"compressed_checksum":"%s","compressed_size":%d}`, md5Of(payload), len(payload))

	if err := os.WriteFile(filepath.Join(folder, packName), payload, 0640); err != nil {
		return err
	}

	if err := os.WriteFile(filepath.Join(folder, metaName), []byte(sidecar), 0640); err != nil {
		return err
	}

	ctx.LogInfof("Testing the local catalog transports")

	provider, err := catalog.NewManifestService(ctx).GetProviderFromConnection("provider=" + constants.LocalStorageProviderType + ";catalog_path=" + root)
	if err != nil {
		ctx.LogErrorf("The directory transport did not claim its own connection: %v", err)

		return err
	}

	reporter := &localContractReporter{ctx: ctx}

	tester.RunContract(reporter, ctx, tester.Contract{
		Provider:     provider,
		CatalogID:    catalogID,
		Version:      "1.0.0",
		Architecture: "amd64",
		Path:         helpers.NormalizeString(catalogID),
		Folder:       root,
		PackFile:     packName,
		MetadataFile: metaName,
		Payload:      payload,
		Checksum:     md5Of(payload),
	})

	if reporter.failed {
		return errors.Newf("the local catalog transport did not honour its contract; see the errors above")
	}

	http, httpErr := catalog.NewManifestService(ctx).GetProviderFromConnection("provider=" + constants.LocalStorageProviderType + ";host=127.0.0.1:1")
	if httpErr != nil {
		ctx.LogErrorf("The http transport did not claim a connection that names a host: %v", httpErr)

		return httpErr
	}

	if http.Name() == provider.Name() {
		ctx.LogErrorf("The directory and http transports answer to the same name; the catalog service keeps one provider per name, so one of them is not registered at all")

		return errors.Newf("the two local transports cannot be told apart")
	}

	ctx.LogInfof("Local catalog transports are healthy")

	return nil
}

func md5Of(content []byte) string {
	sum := md5.Sum(content)

	return hex.EncodeToString(sum[:])
}
