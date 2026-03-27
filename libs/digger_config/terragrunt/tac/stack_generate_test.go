package tac

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gruntwork-io/terragrunt/pkg/options"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/singleflight"
)

func TestDiscoverStackFiles(t *testing.T) {
	absPath, err := filepath.Abs("test_examples/stacks")
	require.NoError(t, err)

	files, err := discoverStackFiles(absPath)
	require.NoError(t, err)

	assert.Len(t, files, 1)
	assert.Equal(t, filepath.Join(absPath, "terragrunt.stack.hcl"), files[0])
}

func TestDiscoverStackFilesNoStacks(t *testing.T) {
	absPath, err := filepath.Abs("test_examples/basic_module")
	require.NoError(t, err)

	files, err := discoverStackFiles(absPath)
	require.NoError(t, err)

	assert.Len(t, files, 0)
}

func TestParseStackFile(t *testing.T) {
	absPath, err := filepath.Abs("test_examples/stacks/terragrunt.stack.hcl")
	require.NoError(t, err)

	opts, err := options.NewTerragruntOptionsWithConfigPath(filepath.Dir(absPath))
	require.NoError(t, err)

	sf, err := parseStackFile(absPath, opts)
	require.NoError(t, err)

	assert.Equal(t, absPath, sf.Path)
	assert.Equal(t, filepath.Dir(absPath), sf.Dir)
	assert.Len(t, sf.Units, 2)

	assert.Equal(t, "vpc", sf.Units[0].Name)
	assert.Equal(t, "./modules/vpc", sf.Units[0].Source)
	assert.Equal(t, "vpc", sf.Units[0].Path)

	assert.Equal(t, "rds", sf.Units[1].Name)
	assert.Equal(t, "./modules/rds", sf.Units[1].Source)
	assert.Equal(t, "rds", sf.Units[1].Path)
}

func TestGenerateStack(t *testing.T) {
	absPath, err := filepath.Abs("test_examples/stacks/terragrunt.stack.hcl")
	require.NoError(t, err)

	opts, err := options.NewTerragruntOptionsWithConfigPath(filepath.Dir(absPath))
	require.NoError(t, err)

	sf, err := parseStackFile(absPath, opts)
	require.NoError(t, err)

	err = generateStack(sf, "")
	require.NoError(t, err)
	defer cleanupStacks(map[string]string{
		filepath.Join(sf.Dir, StackDir, "vpc"): sf.Dir,
	})

	// Verify generated files exist
	vpcHcl := filepath.Join(sf.Dir, StackDir, "vpc", "terragrunt.hcl")
	rdsHcl := filepath.Join(sf.Dir, StackDir, "rds", "terragrunt.hcl")

	_, err = os.Stat(vpcHcl)
	assert.NoError(t, err, "vpc terragrunt.hcl should exist")

	_, err = os.Stat(rdsHcl)
	assert.NoError(t, err, "rds terragrunt.hcl should exist")
}

func TestNormalizeStackPath(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"stacks/.terragrunt-stack/vpc", "stacks/vpc"},
		{"stacks/.terragrunt-stack/rds", "stacks/rds"},
		{".terragrunt-stack/vpc", "vpc"},
		{"no-stack-segment/vpc", "no-stack-segment/vpc"},
		{"a/.terragrunt-stack/b/.terragrunt-stack/c", "a/b/c"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			assert.Equal(t, tt.expected, normalizeStackPath(tt.input))
		})
	}
}

func TestPathContainsStackDir(t *testing.T) {
	assert.True(t, pathContainsStackDir("/foo/.terragrunt-stack/bar"))
	assert.True(t, pathContainsStackDir(".terragrunt-stack/bar"))
	assert.False(t, pathContainsStackDir("/foo/bar/baz"))
}

func TestIsRemoteSource(t *testing.T) {
	// Remote sources
	assert.True(t, isRemoteSource("github.com/org/repo//modules/vpc"))
	assert.True(t, isRemoteSource("github.com/org/repo//modules/vpc?ref=v1.0"))
	assert.True(t, isRemoteSource("gitlab.com/org/repo"))
	assert.True(t, isRemoteSource("bitbucket.org/org/repo"))
	assert.True(t, isRemoteSource("git::https://github.com/org/repo.git"))
	assert.True(t, isRemoteSource("git::https://github.com/org/repo.git//modules/vpc"))
	assert.True(t, isRemoteSource("https://example.com/module.zip"))
	assert.True(t, isRemoteSource("ssh://git@github.com/org/repo.git"))
	assert.True(t, isRemoteSource("git@github.com:org/repo.git"))
	assert.True(t, isRemoteSource("s3::https://s3.amazonaws.com/bucket/module.zip"))

	// Local sources
	assert.False(t, isRemoteSource("./modules/vpc"))
	assert.False(t, isRemoteSource("../shared/vpc"))
	assert.False(t, isRemoteSource("/absolute/path/to/module"))
	assert.False(t, isRemoteSource("modules/vpc"))
}

func TestInjectTokenIntoSource(t *testing.T) {
	token := "ghp_test123"

	// GitHub shorthand
	result := injectTokenIntoSource("github.com/org/repo//modules/vpc?ref=v1.0", token)
	assert.Equal(t, "git::https://x-access-token:ghp_test123@github.com/org/repo.git//modules/vpc?ref=v1.0", result)

	// GitHub shorthand without subdir
	result = injectTokenIntoSource("github.com/org/repo", token)
	assert.Equal(t, "git::https://x-access-token:ghp_test123@github.com/org/repo.git", result)

	// HTTPS URL without auth
	result = injectTokenIntoSource("https://github.com/org/repo.git", token)
	assert.Equal(t, "https://x-access-token:ghp_test123@github.com/org/repo.git", result)

	// git:: prefixed HTTPS URL
	result = injectTokenIntoSource("git::https://github.com/org/repo.git//modules/vpc", token)
	assert.Equal(t, "git::https://x-access-token:ghp_test123@github.com/org/repo.git//modules/vpc", result)

	// Empty token returns source unchanged
	result = injectTokenIntoSource("github.com/org/repo", "")
	assert.Equal(t, "github.com/org/repo", result)

	// Non-GitHub URL without HTTPS - returned unchanged
	result = injectTokenIntoSource("git@github.com:org/repo.git", token)
	assert.Equal(t, "git@github.com:org/repo.git", result)
}

func TestSplitGetterSuffix(t *testing.T) {
	main, suffix := splitGetterSuffix("github.com/org/repo//modules/vpc?ref=v1")
	assert.Equal(t, "github.com/org/repo", main)
	assert.Equal(t, "//modules/vpc?ref=v1", suffix)

	main, suffix = splitGetterSuffix("github.com/org/repo?ref=v1")
	assert.Equal(t, "github.com/org/repo", main)
	assert.Equal(t, "?ref=v1", suffix)

	main, suffix = splitGetterSuffix("github.com/org/repo")
	assert.Equal(t, "github.com/org/repo", main)
	assert.Equal(t, "", suffix)
}

func TestStacksParseIntegration(t *testing.T) {
	resetForRun()

	absPath, err := filepath.Abs("test_examples/stacks")
	require.NoError(t, err)

	// Parse with stacks enabled
	atlantisConfig, _, err := Parse(
		absPath, nil, true, false, true, make([]string, 0),
		false, true, false, true, "", nil, false, "", "_",
		false, false, true, false, false, false,
		true, // enableTerragruntStacks
		"",   // vcsToken
		nil,
	)
	require.NoError(t, err)
	require.NotNil(t, atlantisConfig)

	// Should discover: standalone/terragrunt.hcl + stack-generated vpc and rds
	// The modules/ dir has terragrunt.hcl files too, so they'll be discovered
	projectDirs := make([]string, 0, len(atlantisConfig.Projects))
	for _, p := range atlantisConfig.Projects {
		projectDirs = append(projectDirs, p.Dir)
	}

	// Stack-generated units should be present with normalized paths (no .terragrunt-stack/)
	assert.Contains(t, projectDirs, "vpc")
	assert.Contains(t, projectDirs, "rds")
	// Standalone project
	assert.Contains(t, projectDirs, "standalone")

	// Verify .terragrunt-stack dir was cleaned up
	stackDir := filepath.Join(absPath, StackDir)
	_, err = os.Stat(stackDir)
	assert.True(t, os.IsNotExist(err), ".terragrunt-stack should be cleaned up after Parse()")
}

func TestStacksDisabledFiltersStackPaths(t *testing.T) {
	resetForRun()

	absPath, err := filepath.Abs("test_examples/stacks")
	require.NoError(t, err)

	// Pre-create a .terragrunt-stack dir to test filtering
	stackDir := filepath.Join(absPath, StackDir, "leftover")
	err = os.MkdirAll(stackDir, 0755)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(stackDir, "terragrunt.hcl"), []byte(`terraform { source = "foo" }`), 0644)
	require.NoError(t, err)
	defer os.RemoveAll(filepath.Join(absPath, StackDir))

	// Parse with stacks DISABLED
	getDependenciesCache = newGetDependenciesCache()
	requestGroup = singleflight.Group{}

	atlantisConfig, _, err := Parse(
		absPath, nil, true, false, true, make([]string, 0),
		false, true, false, true, "", nil, false, "", "_",
		false, false, true, false, false, false,
		false, // enableTerragruntStacks disabled
		"",    // vcsToken
		nil,
	)
	require.NoError(t, err)
	require.NotNil(t, atlantisConfig)

	// No project should have .terragrunt-stack in its path
	for _, p := range atlantisConfig.Projects {
		assert.False(t, pathContainsStackDir(p.Dir),
			"project %s should not contain .terragrunt-stack when stacks are disabled", p.Dir)
	}
}
