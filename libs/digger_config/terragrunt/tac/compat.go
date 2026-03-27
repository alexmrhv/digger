package tac

// compat.go provides local definitions for types that were removed or made internal
// in terragrunt v0.99.4 but are needed by the digger parsing code.

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/gruntwork-io/terragrunt/pkg/config"
	"github.com/gruntwork-io/terragrunt/pkg/options"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/tryfunc"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

// PanicWhileParsingConfig is a local replacement for the removed config.PanicWhileParsingConfig.
type PanicWhileParsingConfig struct {
	RecoveredValue interface{}
	ConfigFile     string
}

func (err PanicWhileParsingConfig) Error() string {
	return fmt.Sprintf("recovering panic while parsing '%s': %v", err.ConfigFile, err.RecoveredValue)
}

// Local represents a single local variable definition with a name and an HCL expression.
// This replaces the removed config.Local type.
type Local struct {
	Name string
	Expr hcl.Expression
}

// CtyJsonOutput is a local replacement for the removed config.CtyJsonOutput type.
type CtyJsonOutput struct {
	Value map[string]interface{}
}

// InvalidParameterType is a local replacement for config.InvalidParameterType
// (renamed to InvalidParameterTypeError in v0.99.4).
type InvalidParameterType struct {
	Expected string
	Actual   string
}

func (err InvalidParameterType) Error() string {
	return fmt.Sprintf("Expected param of type %s but got %s", err.Expected, err.Actual)
}

// EvalContextExtensions holds data needed to build an HCL evaluation context.
// This replaces the removed config.EvalContextExtensions type.
type EvalContextExtensions struct {
	Locals                 *cty.Value
	TrackInclude           *config.TrackInclude
	PartialParseDecodeList []config.PartialDecodeSectionType
}

// CreateTerragruntEvalContext builds a minimal HCL evaluation context with
// terragrunt-compatible functions and variable references. Functions are
// provided as no-ops since digger only needs to parse structure, not execute.
func (ext EvalContextExtensions) CreateTerragruntEvalContext(filename string, terragruntOptions *options.TerragruntOptions) (*hcl.EvalContext, error) {
	terragruntDir := filepath.Dir(filename)

	ctx := &hcl.EvalContext{
		Functions: map[string]function.Function{},
		Variables: map[string]cty.Value{},
	}

	// Provide local variables if they have been evaluated
	if ext.Locals != nil && *ext.Locals != cty.NilVal {
		ctx.Variables["local"] = *ext.Locals
	}

	// Provide include variables if available.
	// We use cty.DynamicVal for each include so that arbitrary attribute chains
	// (e.g. include.envcommon.locals.base_source_url when expose=true) resolve
	// without errors. Digger only needs structural parsing, not actual values.
	if ext.TrackInclude != nil && len(ext.TrackInclude.CurrentMap) > 0 {
		includeMap := map[string]cty.Value{}
		for name := range ext.TrackInclude.CurrentMap {
			includeMap[name] = cty.DynamicVal
		}
		ctx.Variables["include"] = cty.ObjectVal(includeMap)
	}

	// Register Terraform/HCL stdlib functions (dirname, basename, format, try, etc.)
	// These are normally provided by Terraform's lang.Scope but that package is internal.
	registerStdlibFunctions(ctx)

	// Register terragrunt-specific functions
	registerTerragruntFunctions(ctx, terragruntDir)

	return ctx, nil
}

// registerStdlibFunctions adds the standard Terraform/HCL functions to the eval context.
func registerStdlibFunctions(ctx *hcl.EvalContext) {
	// Map of Terraform function names to their cty stdlib implementations
	stdlibFns := map[string]function.Function{
		// String functions
		"chomp":       stdlib.ChompFunc,
		"format":      stdlib.FormatFunc,
		"formatlist":  stdlib.FormatListFunc,
		"indent":      stdlib.IndentFunc,
		"join":        stdlib.JoinFunc,
		"lower":       stdlib.LowerFunc,
		"replace":     stdlib.ReplaceFunc,
		"split":       stdlib.SplitFunc,
		"strrev":      stdlib.ReverseFunc,
		"substr":      stdlib.SubstrFunc,
		"title":       stdlib.TitleFunc,
		"trim":        stdlib.TrimFunc,
		"trimprefix":  stdlib.TrimPrefixFunc,
		"trimsuffix":  stdlib.TrimSuffixFunc,
		"trimspace":   stdlib.TrimSpaceFunc,
		"upper":       stdlib.UpperFunc,
		"regex":       stdlib.RegexFunc,
		"regexall":    stdlib.RegexAllFunc,
		"regexreplace": stdlib.RegexReplaceFunc,

		// Numeric functions
		"abs":      stdlib.AbsoluteFunc,
		"ceil":     stdlib.CeilFunc,
		"floor":    stdlib.FloorFunc,
		"log":      stdlib.LogFunc,
		"max":      stdlib.MaxFunc,
		"min":      stdlib.MinFunc,
		"parseint": stdlib.ParseIntFunc,
		"pow":      stdlib.PowFunc,
		"signum":   stdlib.SignumFunc,

		// Collection functions
		"chunklist":    stdlib.ChunklistFunc,
		"coalescelist": stdlib.CoalesceListFunc,
		"compact":      stdlib.CompactFunc,
		"concat":       stdlib.ConcatFunc,
		"contains":     stdlib.ContainsFunc,
		"distinct":     stdlib.DistinctFunc,
		"element":      stdlib.ElementFunc,
		"flatten":      stdlib.FlattenFunc,
		"index":        stdlib.IndexFunc,
		"keys":         stdlib.KeysFunc,
		"length":       stdlib.LengthFunc,
		"lookup":       stdlib.LookupFunc,
		"merge":        stdlib.MergeFunc,
		"range":        stdlib.RangeFunc,
		"reverse":      stdlib.ReverseListFunc,
		"setintersection": stdlib.SetIntersectionFunc,
		"setproduct":   stdlib.SetProductFunc,
		"setsubtract":  stdlib.SetSubtractFunc,
		"setunion":     stdlib.SetUnionFunc,
		"slice":        stdlib.SliceFunc,
		"sort":         stdlib.SortFunc,
		"values":       stdlib.ValuesFunc,
		"zipmap":       stdlib.ZipmapFunc,

		// Encoding functions
		"csvdecode":  stdlib.CSVDecodeFunc,
		"jsonencode": stdlib.JSONEncodeFunc,
		"jsondecode": stdlib.JSONDecodeFunc,

		// Date/time functions
		"formatdate": stdlib.FormatDateFunc,
		"timeadd":    stdlib.TimeAddFunc,

		// General functions
		"coalesce": stdlib.CoalesceFunc,
		"not":      stdlib.NotFunc,
		"and":      stdlib.AndFunc,
		"or":       stdlib.OrFunc,

		// Try/Can (from HCL ext)
		"try": tryfunc.TryFunc,
		"can": tryfunc.CanFunc,
	}

	for name, fn := range stdlibFns {
		ctx.Functions[name] = fn
	}

	// dirname and basename are Terraform builtins not in cty stdlib
	ctx.Functions["dirname"] = function.New(&function.Spec{
		Params: []function.Parameter{{Type: cty.String}},
		Type:   function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			return cty.StringVal(filepath.ToSlash(filepath.Dir(args[0].AsString()))), nil
		},
	})

	ctx.Functions["basename"] = function.New(&function.Spec{
		Params: []function.Parameter{{Type: cty.String}},
		Type:   function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			return cty.StringVal(filepath.Base(args[0].AsString())), nil
		},
	})

	// startswith / endswith / strcontains
	ctx.Functions["startswith"] = function.New(&function.Spec{
		Params: []function.Parameter{{Type: cty.String}, {Type: cty.String}},
		Type:   function.StaticReturnType(cty.Bool),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			str := args[0].AsString()
			prefix := args[1].AsString()
			if len(str) >= len(prefix) && str[:len(prefix)] == prefix {
				return cty.True, nil
			}
			return cty.False, nil
		},
	})

	ctx.Functions["endswith"] = function.New(&function.Spec{
		Params: []function.Parameter{{Type: cty.String}, {Type: cty.String}},
		Type:   function.StaticReturnType(cty.Bool),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			str := args[0].AsString()
			suffix := args[1].AsString()
			if len(str) >= len(suffix) && str[len(str)-len(suffix):] == suffix {
				return cty.True, nil
			}
			return cty.False, nil
		},
	})

	ctx.Functions["strcontains"] = function.New(&function.Spec{
		Params: []function.Parameter{{Type: cty.String}, {Type: cty.String}},
		Type:   function.StaticReturnType(cty.Bool),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			str := args[0].AsString()
			substr := args[1].AsString()
			for i := 0; i <= len(str)-len(substr); i++ {
				if str[i:i+len(substr)] == substr {
					return cty.True, nil
				}
			}
			return cty.False, nil
		},
	})

	// tostring / tonumber / tobool / tolist / toset / tomap
	ctx.Functions["tostring"] = function.New(&function.Spec{
		Params: []function.Parameter{{Type: cty.DynamicPseudoType}},
		Type:   function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			return args[0], nil
		},
	})

	ctx.Functions["tonumber"] = function.New(&function.Spec{
		Params: []function.Parameter{{Type: cty.DynamicPseudoType}},
		Type:   function.StaticReturnType(cty.Number),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			return args[0], nil
		},
	})

	ctx.Functions["tobool"] = function.New(&function.Spec{
		Params: []function.Parameter{{Type: cty.DynamicPseudoType}},
		Type:   function.StaticReturnType(cty.Bool),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			return args[0], nil
		},
	})
}

// registerTerragruntFunctions adds terragrunt-specific functions to the eval context.
func registerTerragruntFunctions(ctx *hcl.EvalContext, terragruntDir string) {
	noopStringFn := function.New(&function.Spec{
		VarParam: &function.Parameter{Type: cty.String},
		Type:     function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			return cty.StringVal(""), nil
		},
	})

	// get_terragrunt_dir returns the directory of the current config file
	ctx.Functions["get_terragrunt_dir"] = function.New(&function.Spec{
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			return cty.StringVal(terragruntDir), nil
		},
	})

	ctx.Functions["get_original_terragrunt_dir"] = ctx.Functions["get_terragrunt_dir"]
	ctx.Functions["get_parent_terragrunt_dir"] = ctx.Functions["get_terragrunt_dir"]

	// path_relative_to_include returns "." as a safe default
	ctx.Functions["path_relative_to_include"] = function.New(&function.Spec{
		VarParam: &function.Parameter{Type: cty.String},
		Type:     function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			return cty.StringVal("."), nil
		},
	})
	ctx.Functions["path_relative_from_include"] = ctx.Functions["path_relative_to_include"]

	// find_in_parent_folders walks up from the PARENT of the current config directory to find a file
	ctx.Functions["find_in_parent_folders"] = function.New(&function.Spec{
		VarParam: &function.Parameter{Type: cty.String},
		Type:     function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			target := "terragrunt.hcl"
			if len(args) > 0 {
				target = args[0].AsString()
			}
			// Start from the parent of the current config directory, not the directory itself.
			// This matches terragrunt's behavior of searching parent folders.
			dir := filepath.Dir(terragruntDir)
			for {
				candidate := filepath.Join(dir, target)
				if _, err := os.Stat(candidate); err == nil {
					relPath, err := filepath.Rel(terragruntDir, candidate)
					if err != nil {
						return cty.StringVal(candidate), nil
					}
					return cty.StringVal(relPath), nil
				}
				parent := filepath.Dir(dir)
				if parent == dir {
					return cty.StringVal(""), nil
				}
				dir = parent
			}
		},
	})

	// Register common functions as no-ops
	noopFnNames := []string{
		config.FuncNameSopsDecryptFile,
		config.FuncNameGetEnv,
		"get_repo_root",
		"get_path_from_repo_root",
		"get_path_to_repo_root",
		"get_aws_account_id",
		"get_aws_caller_identity_arn",
		"get_aws_caller_identity_user_id",
		"get_terraform_commands_that_need_vars",
		"get_terraform_commands_that_need_locking",
		"get_terraform_commands_that_need_input",
		"get_terraform_commands_that_need_parallelism",
		"get_terraform_command",
		"get_default_retryable_errors",
		"get_terraform_cli_args",
		"get_terragrunt_source_cli_flag",
		"get_working_dir",
		"run_cmd",
		"read_tfvars_file",
		"get_platform",
	}
	for _, name := range noopFnNames {
		if _, exists := ctx.Functions[name]; !exists {
			ctx.Functions[name] = noopStringFn
		}
	}

	// read_terragrunt_config returns cty.DynamicVal so that any attribute access
	// chain (e.g. read_terragrunt_config(...).locals.account_name) succeeds.
	// DynamicVal propagates through attribute access, returning DynamicVal for each step.
	ctx.Functions["read_terragrunt_config"] = function.New(&function.Spec{
		VarParam: &function.Parameter{Type: cty.DynamicPseudoType},
		Type:     function.StaticReturnType(cty.DynamicPseudoType),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			return cty.DynamicVal, nil
		},
	})
}

// TerragruntConfigCache is a simple thread-safe cache for parsed configs.
type TerragruntConfigCache struct {
	mu    sync.RWMutex
	cache map[string]config.TerragruntConfig
}

func NewTerragruntConfigCache() *TerragruntConfigCache {
	return &TerragruntConfigCache{
		cache: make(map[string]config.TerragruntConfig),
	}
}

func (c *TerragruntConfigCache) Get(key string) (config.TerragruntConfig, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.cache[key]
	return v, ok
}

func (c *TerragruntConfigCache) Put(key string, value config.TerragruntConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache[key] = value
}
