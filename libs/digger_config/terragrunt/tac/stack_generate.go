package tac

import (
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	getter "github.com/hashicorp/go-getter"
	"github.com/gruntwork-io/terragrunt/pkg/options"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
)

const (
	// DefaultStackFile is the filename for terragrunt stack configuration files.
	DefaultStackFile = "terragrunt.stack.hcl"
	// StackDir is the directory name where generated stack units are placed.
	StackDir = ".terragrunt-stack"
)

// stackConfigFile is used for HCL decoding of terragrunt.stack.hcl files.
type stackConfigFile struct {
	Units  []stackUnit `hcl:"unit,block"`
	Remain hcl.Body    `hcl:",remain"`
}

// stackUnit represents a unit block in terragrunt.stack.hcl.
type stackUnit struct {
	Name   string   `hcl:",label"`
	Source string   `hcl:"source,attr"`
	Path   string   `hcl:"path,attr"`
	Remain hcl.Body `hcl:",remain"`
}

// StackFile holds parsed stack file information.
type StackFile struct {
	Path  string
	Dir   string
	Units []StackUnit
}

// StackUnit holds a single unit's parsed configuration.
type StackUnit struct {
	Name   string
	Source string
	Path   string
}

// discoverStackFiles walks gitRoot and finds all terragrunt.stack.hcl files.
func discoverStackFiles(gitRoot string) ([]string, error) {
	var stackFiles []string
	err := filepath.WalkDir(gitRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // skip dirs we can't read
		}
		if d.IsDir() {
			base := d.Name()
			if strings.HasPrefix(base, ".") && base != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == DefaultStackFile {
			stackFiles = append(stackFiles, path)
		}
		return nil
	})
	return stackFiles, err
}

// parseStackFile parses a terragrunt.stack.hcl file and extracts unit definitions.
func parseStackFile(stackFilePath string, terragruntOptions *options.TerragruntOptions) (*StackFile, error) {
	content, err := os.ReadFile(stackFilePath)
	if err != nil {
		return nil, fmt.Errorf("reading stack file %s: %w", stackFilePath, err)
	}

	parser := hclparse.NewParser()
	file, err := parseHcl(parser, string(content), stackFilePath)
	if err != nil {
		return nil, fmt.Errorf("parsing stack file %s: %w", stackFilePath, err)
	}

	// Evaluate locals block so that unit source/path can reference local values
	contextExtensions := &EvalContextExtensions{}
	locals, evalErr := evaluateLocalsBlock(terragruntOptions, parser, file, stackFilePath, contextExtensions)
	if evalErr != nil {
		slog.Warn("Could not evaluate locals in stack file, proceeding without locals",
			"path", stackFilePath, "error", evalErr)
	}

	if locals != nil {
		localsAsCtyVal, err := convertValuesMapToCtyVal(locals)
		if err == nil {
			contextExtensions.Locals = &localsAsCtyVal
		}
	}

	evalCtx, err := CreateTerragruntEvalContext(*contextExtensions, stackFilePath, terragruntOptions)
	if err != nil {
		return nil, fmt.Errorf("creating eval context for stack file %s: %w", stackFilePath, err)
	}

	var stackCfg stackConfigFile
	if err := decodeHcl(file, stackFilePath, &stackCfg, evalCtx); err != nil {
		return nil, fmt.Errorf("decoding stack file %s: %w", stackFilePath, err)
	}

	sf := &StackFile{
		Path: stackFilePath,
		Dir:  filepath.Dir(stackFilePath),
	}

	for _, unit := range stackCfg.Units {
		sf.Units = append(sf.Units, StackUnit{
			Name:   unit.Name,
			Source: unit.Source,
			Path:   unit.Path,
		})
	}

	return sf, nil
}

// isRemoteSource returns true if the source string looks like a remote URL
// (e.g., github.com/..., git::https://..., https://...) rather than a local path.
func isRemoteSource(source string) bool {
	// go-getter prefixes like git::, hg::, s3::, gcs::
	if regexp.MustCompile(`^[a-z][a-z0-9+\-]*::`).MatchString(source) {
		return true
	}
	// GitHub/GitLab/Bitbucket shorthand: github.com/org/repo
	if regexp.MustCompile(`^(github\.com|gitlab\.com|bitbucket\.org)/`).MatchString(source) {
		return true
	}
	// Explicit URL schemes
	if strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "http://") ||
		strings.HasPrefix(source, "ssh://") || strings.HasPrefix(source, "git@") {
		return true
	}
	return false
}

// injectTokenIntoSource rewrites a GitHub-style source URL to include HTTPS token auth.
// For non-GitHub URLs or unrecognized formats, returns the source unchanged.
func injectTokenIntoSource(source, token string) string {
	if token == "" {
		return source
	}

	// Extract go-getter prefix (e.g., "git::")
	prefix := ""
	remainder := source
	if idx := strings.Index(source, "::"); idx != -1 {
		prefix = source[:idx+2]
		remainder = source[idx+2:]
	}

	// Handle github.com/org/repo shorthand -> git::https://x-access-token:TOKEN@github.com/org/repo.git
	if regexp.MustCompile(`^(github\.com|gitlab\.com|bitbucket\.org)/`).MatchString(remainder) {
		// Split off any //subdir or ?ref= suffix
		mainPath, suffix := splitGetterSuffix(remainder)
		return fmt.Sprintf("git::https://x-access-token:%s@%s.git%s", url.PathEscape(token), mainPath, suffix)
	}

	// Handle https:// URLs — inject token as basic auth
	if strings.HasPrefix(remainder, "https://") {
		parsed, err := url.Parse(remainder)
		if err == nil && parsed.User == nil {
			parsed.User = url.UserPassword("x-access-token", token)
			return prefix + parsed.String()
		}
	}

	return source
}

// splitGetterSuffix splits a go-getter source into the main path and any
// //subdir and/or ?ref= suffix. E.g.:
//
//	"github.com/org/repo//modules/vpc?ref=v1" -> ("github.com/org/repo", "//modules/vpc?ref=v1")
func splitGetterSuffix(source string) (string, string) {
	// Find //subdir marker
	if idx := strings.Index(source, "//"); idx != -1 {
		return source[:idx], source[idx:]
	}
	// Find ?query marker
	if idx := strings.Index(source, "?"); idx != -1 {
		return source[:idx], source[idx:]
	}
	return source, ""
}

// fetchRemoteSource downloads a remote source to destDir using go-getter.
// It tries the provided token first, then falls back to DIGGER_CATALOG_ACCESS_TOKEN.
func fetchRemoteSource(source, destDir, vcsToken string) error {
	// Try with provided VCS token first
	if vcsToken != "" {
		authedSource := injectTokenIntoSource(source, vcsToken)
		err := getterGet(destDir, authedSource)
		if err == nil {
			return nil
		}
		slog.Debug("Failed to fetch with VCS token, trying fallback", "source", source, "error", err)
	}

	// Fallback to catalog access token
	catalogToken := os.Getenv("DIGGER_CATALOG_ACCESS_TOKEN")
	if catalogToken != "" {
		authedSource := injectTokenIntoSource(source, catalogToken)
		err := getterGet(destDir, authedSource)
		if err == nil {
			return nil
		}
		slog.Debug("Failed to fetch with catalog token", "source", source, "error", err)
	}

	// Try without any token (public repos)
	err := getterGet(destDir, source)
	if err != nil {
		hint := ""
		if vcsToken == "" && catalogToken == "" {
			hint = " (for private repos, set DIGGER_CATALOG_ACCESS_TOKEN)"
		}
		return fmt.Errorf("failed to fetch remote source %s%s: %w", source, hint, err)
	}
	return nil
}

// getterGet wraps go-getter's GetAny for downloading remote sources.
func getterGet(dst, src string) error {
	pwd, err := os.Getwd()
	if err != nil {
		return err
	}
	client := &getter.Client{
		Src:  src,
		Dst:  dst,
		Pwd:  pwd,
		Mode: getter.ClientModeAny,
	}
	return client.Get()
}

// generateStack creates .terragrunt-stack/ directories with copied source files for each unit.
// For local sources, files are copied directly. For remote sources, go-getter is used with
// optional token authentication.
func generateStack(sf *StackFile, vcsToken string) error {
	stackOutputDir := filepath.Join(sf.Dir, StackDir)

	for _, unit := range sf.Units {
		unitDestDir := filepath.Join(stackOutputDir, unit.Path)

		if isRemoteSource(unit.Source) {
			if err := fetchRemoteSource(unit.Source, unitDestDir, vcsToken); err != nil {
				return fmt.Errorf("fetching remote source for unit %q: %w", unit.Name, err)
			}
			slog.Debug("Generated stack unit from remote source", "name", unit.Name, "dest", unitDestDir, "source", unit.Source)
			continue
		}

		// Local source handling
		sourcePath := unit.Source
		if !filepath.IsAbs(sourcePath) {
			sourcePath = filepath.Join(sf.Dir, sourcePath)
		}

		// Clean the path to resolve any ../ segments
		sourcePath = filepath.Clean(sourcePath)

		info, err := os.Stat(sourcePath)
		if err != nil {
			return fmt.Errorf("stack unit %q source %q not found: %w", unit.Name, unit.Source, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("stack unit %q source %q is not a directory", unit.Name, unit.Source)
		}

		if err := copyDir(sourcePath, unitDestDir); err != nil {
			return fmt.Errorf("copying source for unit %q: %w", unit.Name, err)
		}

		slog.Debug("Generated stack unit", "name", unit.Name, "dest", unitDestDir, "source", sourcePath)
	}

	return nil
}

// processAllStacks discovers, parses, and generates all terragrunt stacks under gitRoot.
// vcsToken is used for authenticating remote source downloads.
// Returns a map from generated path -> original stack directory for cleanup and path normalization.
func processAllStacks(gitRoot string, terragruntOptions *options.TerragruntOptions, vcsToken string) (map[string]string, error) {
	stackFiles, err := discoverStackFiles(gitRoot)
	if err != nil {
		return nil, fmt.Errorf("discovering stack files: %w", err)
	}

	if len(stackFiles) == 0 {
		return nil, nil
	}

	slog.Info("Found terragrunt stack files", "count", len(stackFiles))

	stackPathMap := make(map[string]string)

	for _, stackFilePath := range stackFiles {
		sf, err := parseStackFile(stackFilePath, terragruntOptions)
		if err != nil {
			return nil, fmt.Errorf("parsing stack file %s: %w", stackFilePath, err)
		}

		if err := generateStack(sf, vcsToken); err != nil {
			return nil, fmt.Errorf("generating stack from %s: %w", stackFilePath, err)
		}

		stackOutputDir := filepath.Join(sf.Dir, StackDir)
		for _, unit := range sf.Units {
			generatedPath := filepath.Join(stackOutputDir, unit.Path)
			stackPathMap[generatedPath] = sf.Dir
		}
	}

	return stackPathMap, nil
}

// cleanupStacks removes all generated .terragrunt-stack/ directories.
func cleanupStacks(stackPathMap map[string]string) {
	cleaned := make(map[string]bool)
	for _, stackDir := range stackPathMap {
		stackOutputDir := filepath.Join(stackDir, StackDir)
		if cleaned[stackOutputDir] {
			continue
		}
		cleaned[stackOutputDir] = true
		if err := os.RemoveAll(stackOutputDir); err != nil {
			slog.Warn("Failed to clean up stack directory", "path", stackOutputDir, "error", err)
		}
	}
}

// normalizeStackPath strips .terragrunt-stack/ segments from a path.
func normalizeStackPath(p string) string {
	parts := strings.Split(filepath.ToSlash(p), "/")
	var result []string
	for _, part := range parts {
		if part == StackDir {
			continue
		}
		result = append(result, part)
	}
	return strings.Join(result, "/")
}

// pathContainsStackDir returns true if the path contains a .terragrunt-stack segment.
func pathContainsStackDir(p string) bool {
	return strings.Contains(filepath.ToSlash(p), StackDir)
}

// FindParentStackFile walks up the directory tree from root/projectDir looking for a terragrunt.stack.hcl file.
// Returns the path to the stack file if found, or empty string if not.
func FindParentStackFile(root, projectDir string) string {
	dir := filepath.Join(root, projectDir)
	absRoot := filepath.Clean(root)
	for {
		candidate := filepath.Join(dir, DefaultStackFile)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir || !strings.HasPrefix(parent, absRoot) {
			break
		}
		dir = parent
	}
	return ""
}

// copyDir recursively copies a directory tree from src to dst.
func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		relPath, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}

		dstPath := filepath.Join(dst, relPath)

		if d.IsDir() {
			return os.MkdirAll(dstPath, 0755)
		}

		return copyFile(path, dstPath)
	})
}

// copyFile copies a single file from src to dst.
func copyFile(src, dst string) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}

	dstFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer dstFile.Close()

	_, err = io.Copy(dstFile, srcFile)
	return err
}
