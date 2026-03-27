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

const stacksExampleDir = "test_examples/terragrunt-infrastructure-live-stacks-example"

func TestDiscoverStackFiles(t *testing.T) {
	absPath, err := filepath.Abs(stacksExampleDir)
	require.NoError(t, err)

	files, err := discoverStackFiles(absPath)
	require.NoError(t, err)

	assert.Len(t, files, 2)

	// Collect relative paths for easier assertion
	relPaths := make([]string, len(files))
	for i, f := range files {
		rel, _ := filepath.Rel(absPath, f)
		relPaths[i] = filepath.ToSlash(rel)
	}
	assert.Contains(t, relPaths, "non-prod/us-east-1/stateful-lambda-service/terragrunt.stack.hcl")
	assert.Contains(t, relPaths, "prod/us-east-1/stateful-lambda-service/terragrunt.stack.hcl")
}

func TestDiscoverStackFilesNoStacks(t *testing.T) {
	absPath, err := filepath.Abs("test_examples/basic_module")
	require.NoError(t, err)

	files, err := discoverStackFiles(absPath)
	require.NoError(t, err)

	assert.Len(t, files, 0)
}

func TestParseStackFile(t *testing.T) {
	absPath, err := filepath.Abs(filepath.Join(stacksExampleDir, "non-prod/us-east-1/stateful-lambda-service/terragrunt.stack.hcl"))
	require.NoError(t, err)

	opts, err := options.NewTerragruntOptionsWithConfigPath(filepath.Dir(absPath))
	require.NoError(t, err)

	sf, err := parseStackFile(absPath, opts)
	require.NoError(t, err)

	assert.Equal(t, absPath, sf.Path)
	assert.Equal(t, filepath.Dir(absPath), sf.Dir)
	assert.Len(t, sf.Units, 3)

	assert.Equal(t, "lambda_service", sf.Units[0].Name)
	assert.Equal(t, "../../../_units/js-lambda-stateful-service", sf.Units[0].Source)
	assert.Equal(t, "service", sf.Units[0].Path)

	assert.Equal(t, "db", sf.Units[1].Name)
	assert.Equal(t, "../../../_units/dynamodb-table", sf.Units[1].Source)
	assert.Equal(t, "db", sf.Units[1].Path)

	assert.Equal(t, "role", sf.Units[2].Name)
	assert.Equal(t, "../../../_units/lambda-iam-role-to-dynamodb", sf.Units[2].Source)
	assert.Equal(t, "roles/lambda-iam-role-to-dynamodb", sf.Units[2].Path)
}

func TestGenerateStack(t *testing.T) {
	absPath, err := filepath.Abs(filepath.Join(stacksExampleDir, "non-prod/us-east-1/stateful-lambda-service/terragrunt.stack.hcl"))
	require.NoError(t, err)

	opts, err := options.NewTerragruntOptionsWithConfigPath(filepath.Dir(absPath))
	require.NoError(t, err)

	sf, err := parseStackFile(absPath, opts)
	require.NoError(t, err)

	err = generateStack(sf, "")
	require.NoError(t, err)
	defer cleanupStacks(map[string]string{
		filepath.Join(sf.Dir, StackDir, "service"): sf.Dir,
	})

	// Verify generated files exist for all three units
	serviceHcl := filepath.Join(sf.Dir, StackDir, "service", "terragrunt.hcl")
	dbHcl := filepath.Join(sf.Dir, StackDir, "db", "terragrunt.hcl")
	roleHcl := filepath.Join(sf.Dir, StackDir, "roles", "lambda-iam-role-to-dynamodb", "terragrunt.hcl")

	_, err = os.Stat(serviceHcl)
	assert.NoError(t, err, "service terragrunt.hcl should exist")

	_, err = os.Stat(dbHcl)
	assert.NoError(t, err, "db terragrunt.hcl should exist")

	_, err = os.Stat(roleHcl)
	assert.NoError(t, err, "role terragrunt.hcl should exist")
}

func TestNormalizeStackPath(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"non-prod/us-east-1/stateful-lambda-service/.terragrunt-stack/service", "non-prod/us-east-1/stateful-lambda-service/service"},
		{"non-prod/us-east-1/stateful-lambda-service/.terragrunt-stack/db", "non-prod/us-east-1/stateful-lambda-service/db"},
		{".terragrunt-stack/service", "service"},
		{"no-stack-segment/service", "no-stack-segment/service"},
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

	absPath, err := filepath.Abs(stacksExampleDir)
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

	projectDirs := make([]string, 0, len(atlantisConfig.Projects))
	for _, p := range atlantisConfig.Projects {
		projectDirs = append(projectDirs, p.Dir)
	}

	// Stack-generated units should be present with normalized paths (no .terragrunt-stack/)
	// non-prod stack units
	assert.Contains(t, projectDirs, "non-prod/us-east-1/stateful-lambda-service/service")
	assert.Contains(t, projectDirs, "non-prod/us-east-1/stateful-lambda-service/db")
	assert.Contains(t, projectDirs, "non-prod/us-east-1/stateful-lambda-service/roles/lambda-iam-role-to-dynamodb")
	// prod stack units
	assert.Contains(t, projectDirs, "prod/us-east-1/stateful-lambda-service/service")
	assert.Contains(t, projectDirs, "prod/us-east-1/stateful-lambda-service/db")
	assert.Contains(t, projectDirs, "prod/us-east-1/stateful-lambda-service/roles/lambda-iam-role-to-dynamodb")

	// Verify .terragrunt-stack dirs were cleaned up
	nonProdStackDir := filepath.Join(absPath, "non-prod/us-east-1/stateful-lambda-service", StackDir)
	_, err = os.Stat(nonProdStackDir)
	assert.True(t, os.IsNotExist(err), ".terragrunt-stack should be cleaned up after Parse()")

	prodStackDir := filepath.Join(absPath, "prod/us-east-1/stateful-lambda-service", StackDir)
	_, err = os.Stat(prodStackDir)
	assert.True(t, os.IsNotExist(err), ".terragrunt-stack should be cleaned up after Parse()")
}

func TestStacksDisabledFiltersStackPaths(t *testing.T) {
	resetForRun()

	absPath, err := filepath.Abs(stacksExampleDir)
	require.NoError(t, err)

	// Pre-create a .terragrunt-stack dir to test filtering
	stackDir := filepath.Join(absPath, "non-prod/us-east-1/stateful-lambda-service", StackDir, "leftover")
	err = os.MkdirAll(stackDir, 0755)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(stackDir, "terragrunt.hcl"), []byte(`terraform { source = "foo" }`), 0644)
	require.NoError(t, err)
	defer os.RemoveAll(filepath.Join(absPath, "non-prod/us-east-1/stateful-lambda-service", StackDir))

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
