package tac

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/gruntwork-io/go-commons/errors"
	"github.com/gruntwork-io/terragrunt/pkg/config"
	tglog "github.com/gruntwork-io/terragrunt/pkg/log"
	"github.com/gruntwork-io/terragrunt/pkg/options"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// terragruntDependencies is a struct that can be used to only decode the dependencies block.
type terragruntDependencies struct {
	Dependencies *config.ModuleDependencies `hcl:"dependencies,block"`
	Remain       hcl.Body                   `hcl:",remain"`
}

// terragruntTerraform is a struct that can be used to only decode the terraform block
type terragruntTerraform struct {
	Terraform *config.TerraformConfig `hcl:"terraform,block"`
	Remain    hcl.Body                `hcl:",remain"`
}

// terragruntTerraformSource is a struct that can be used to only decode the terraform block, and only the source
// attribute.
type terragruntTerraformSource struct {
	Terraform *terraformConfigSourceOnly `hcl:"terraform,block"`
	Remain    hcl.Body                   `hcl:",remain"`
}

// terragruntDependency is a struct that can be used to only decode the dependency blocks in the terragrunt config
type terragruntDependency struct {
	Dependencies []config.Dependency `hcl:"dependency,block"`
	Remain       hcl.Body            `hcl:",remain"`
}

// terraformConfigSourceOnly is a struct that can be used to decode only the source attribute of the terraform block.
type terraformConfigSourceOnly struct {
	Source *string  `hcl:"source,attr"`
	Remain hcl.Body `hcl:",remain"`
}

// terragruntFlags is a struct that can be used to only decode the flag attributes (skip and prevent_destroy)
type terragruntFlags struct {
	IamRole        *string  `hcl:"iam_role,attr"`
	PreventDestroy *bool    `hcl:"prevent_destroy,attr"`
	Skip           *bool    `hcl:"skip,attr"`
	Remain         hcl.Body `hcl:",remain"`
}

// terragruntVersionConstraints is a struct that can be used to only decode the attributes related to constraining the
// versions of terragrunt and terraform.
type terragruntVersionConstraints struct {
	TerragruntVersionConstraint *string  `hcl:"terragrunt_version_constraint,attr"`
	TerraformVersionConstraint  *string  `hcl:"terraform_version_constraint,attr"`
	TerraformBinary             *string  `hcl:"terraform_binary,attr"`
	Remain                      hcl.Body `hcl:",remain"`
}

type remoteStateConfigGenerate struct {
	Path     string `cty:"path"`
	IfExists string `cty:"if_exists"`
}

// Configuration for Terraform remote state as parsed from a terragrunt.hcl config file
type remoteStateConfigFile struct {
	Backend                       string                     `hcl:"backend,attr"`
	DisableInit                   *bool                      `hcl:"disable_init,attr"`
	DisableDependencyOptimization *bool                      `hcl:"disable_dependency_optimization,attr"`
	Generate                      *remoteStateConfigGenerate `hcl:"generate,attr"`
	Config                        cty.Value                  `hcl:"config,attr"`
}

func partialParseIncludedConfig(includedConfig *config.IncludeConfig, terragruntOptions *options.TerragruntOptions, decodeList []config.PartialDecodeSectionType) (*config.TerragruntConfig, error) {
	if includedConfig.Path == "" {
		return nil, errors.WithStackTrace(fmt.Errorf("include config missing path in %s", terragruntOptions.TerragruntConfigPath))
	}

	includePath := includedConfig.Path

	if !filepath.IsAbs(includePath) {
		includePath = filepath.Join(filepath.Dir(terragruntOptions.TerragruntConfigPath), includePath)
	}

	return PartialParseConfigFile(
		includePath,
		terragruntOptions,
		includedConfig,
		decodeList,
	)
}

// handleIncludePartial merges the a partially parsed include config into the child config according to the strategy
// specified by the user.
func handleIncludePartial(
	config2 *config.TerragruntConfig,
	trackInclude *config.TrackInclude,
	terragruntOptions *options.TerragruntOptions,
	decodeList []config.PartialDecodeSectionType,
) (*config.TerragruntConfig, error) {
	if trackInclude == nil {
		return nil, fmt.Errorf("You reached an impossible condition. This is most likely a bug in terragrunt. Please open an issue at github.com/gruntwork-io/terragrunt with this error message. Code: HANDLE_INCLUDE_PARTIAL_NIL_INCLUDE_CONFIG")
	}

	includeList := trackInclude.CurrentList
	baseConfig := config2
	for i := len(includeList) - 1; i >= 0; i-- {
		includeConfig := includeList[i]
		mergeStrategy, err := includeConfig.GetMergeStrategy()
		if err != nil {
			return nil, err
		}

		parsedIncludeConfig, err := partialParseIncludedConfig(&includeConfig, terragruntOptions, decodeList)
		if err != nil {
			return nil, err
		}

		switch mergeStrategy {
		case config.NoMerge:
			slog.Debug("[Partial] Included config has strategy no merge", "path", includeConfig.Path)
		case config.ShallowMerge:
			slog.Debug("[Partial] Included config has strategy shallow merge", "path", includeConfig.Path)
			if err := parsedIncludeConfig.Merge(tglog.Default(), baseConfig, terragruntOptions); err != nil {
				return nil, err
			}
			baseConfig = parsedIncludeConfig
		case config.DeepMerge:
			slog.Debug("[Partial] Included config has strategy deep merge", "path", includeConfig.Path)
			if err := parsedIncludeConfig.DeepMerge(tglog.Default(), baseConfig, terragruntOptions); err != nil {
				return nil, err
			}
			baseConfig = parsedIncludeConfig
		default:
			return nil, fmt.Errorf("You reached an impossible condition. This is most likely a bug in terragrunt. Please open an issue at github.com/gruntwork-io/terragrunt with this error message. Code: UNKNOWN_MERGE_STRATEGY_%s_PARTIAL", mergeStrategy)
		}
	}
	return baseConfig, nil
}

// sanitizeUnknownValues walks a cty.Value and replaces any unknown values
// (e.g. from read_terragrunt_config returning cty.DynamicVal) with cty.NullVal
// so the value can be JSON-marshaled.
func sanitizeUnknownValues(val cty.Value) cty.Value {
	if !val.IsKnown() {
		return cty.NullVal(cty.DynamicPseudoType)
	}
	ty := val.Type()
	if ty.IsObjectType() {
		attrVals := map[string]cty.Value{}
		for k, v := range val.AsValueMap() {
			attrVals[k] = sanitizeUnknownValues(v)
		}
		if len(attrVals) == 0 {
			return val
		}
		attrTypes := map[string]cty.Type{}
		for k, v := range attrVals {
			attrTypes[k] = v.Type()
		}
		return cty.ObjectVal(attrVals)
	}
	if ty.IsMapType() {
		elemVals := map[string]cty.Value{}
		for k, v := range val.AsValueMap() {
			elemVals[k] = sanitizeUnknownValues(v)
		}
		if len(elemVals) == 0 {
			return val
		}
		return cty.MapVal(elemVals)
	}
	if ty.IsListType() || ty.IsTupleType() || ty.IsSetType() {
		if !val.CanIterateElements() || val.LengthInt() == 0 {
			return val
		}
		var elems []cty.Value
		for it := val.ElementIterator(); it.Next(); {
			_, v := it.Element()
			elems = append(elems, sanitizeUnknownValues(v))
		}
		if ty.IsListType() {
			return cty.ListVal(elems)
		}
		if ty.IsTupleType() {
			return cty.TupleVal(elems)
		}
		return cty.SetVal(elems)
	}
	return val
}

// This is a hacky workaround to convert a cty Value to a Go map[string]interface{}.
func parseCtyValueToMap(value cty.Value) (map[string]interface{}, error) {
	// Replace any unknown values (e.g. from read_terragrunt_config no-ops)
	// with nulls so they can be serialized.
	sanitized := sanitizeUnknownValues(value)
	jsonBytes, err := ctyjson.Marshal(sanitized, cty.DynamicPseudoType)
	if err != nil {
		return nil, errors.WithStackTrace(err)
	}

	var ctyJsonOutput CtyJsonOutput
	if err := json.Unmarshal(jsonBytes, &ctyJsonOutput); err != nil {
		return nil, errors.WithStackTrace(err)
	}

	return ctyJsonOutput.Value, nil
}

// terragruntRemoteState is a struct that can be used to only decode the remote_state blocks in the terragrunt config
type terragruntRemoteState struct {
	RemoteState *remoteStateConfigFile `hcl:"remote_state,block"`
	Remain      hcl.Body               `hcl:",remain"`
}

type InvalidPartialBlockName struct {
	sectionCode config.PartialDecodeSectionType
}

func (err InvalidPartialBlockName) Error() string {
	return fmt.Sprintf("Unrecognized partial block code %d. This is most likely an error in terragrunt. Please file a bug report on the project repository.", err.sectionCode)
}

func isEnabled(dependencyConfig config.Dependency) bool {
	if dependencyConfig.Enabled == nil {
		return true
	}
	return *dependencyConfig.Enabled
}

func dependencyBlocksToModuleDependencies(decodedDependencyBlocks []config.Dependency) *config.ModuleDependencies {
	if len(decodedDependencyBlocks) == 0 {
		return nil
	}

	paths := []string{}
	for _, decodedDependencyBlock := range decodedDependencyBlocks {
		if !isEnabled(decodedDependencyBlock) {
			continue
		}
		paths = append(paths, decodedDependencyBlock.ConfigPath.AsString())
	}

	return &config.ModuleDependencies{Paths: paths}
}

func PartialParseConfigString(
	configString string,
	terragruntOptions *options.TerragruntOptions,
	includeFromChild *config.IncludeConfig,
	filename string,
	decodeList []config.PartialDecodeSectionType,
) (*config.TerragruntConfig, error) {
	parser := hclparse.NewParser()
	file, err := parseHcl(parser, configString, filename)
	if err != nil {
		return nil, err
	}

	contextExtensions, err := DecodeBaseBlocks(terragruntOptions, parser, file, filename, includeFromChild, decodeList)
	if err != nil {
		return nil, err
	}

	output := config.TerragruntConfig{IsPartial: true}

	// Set parsed Locals on the parsed config
	if contextExtensions.Locals != nil && *contextExtensions.Locals != cty.NilVal {
		localsParsed, err := parseCtyValueToMap(*contextExtensions.Locals)
		if err != nil {
			return nil, err
		}
		output.Locals = localsParsed
	}

	evalContext, err := CreateTerragruntEvalContext(*contextExtensions, filename, terragruntOptions)
	if err != nil {
		return nil, err
	}

	for _, decode := range decodeList {
		switch decode {
		case config.DependenciesBlock:
			decoded := terragruntDependencies{}
			err := decodeHcl(file, filename, &decoded, evalContext)
			if err != nil {
				// Non-fatal: blocks may contain unknown values from read_terragrunt_config etc.
				slog.Debug("Skipping DependenciesBlock decode due to unknown values", "file", filename, "error", err)
			} else if output.Dependencies != nil {
				output.Dependencies.Merge(decoded.Dependencies)
			} else {
				output.Dependencies = decoded.Dependencies
			}

		case config.TerraformBlock:
			decoded := terragruntTerraform{}
			err := decodeHcl(file, filename, &decoded, evalContext)
			if err != nil {
				slog.Debug("Skipping TerraformBlock decode due to unknown values", "file", filename, "error", err)
			} else {
				output.Terraform = decoded.Terraform
			}

		case config.TerraformSource:
			decoded := terragruntTerraformSource{}
			err := decodeHcl(file, filename, &decoded, evalContext)
			if err != nil {
				slog.Debug("Skipping TerraformSource decode due to unknown values", "file", filename, "error", err)
			} else if decoded.Terraform != nil {
				output.Terraform = &config.TerraformConfig{Source: decoded.Terraform.Source}
			}

		case config.DependencyBlock:
			decoded := terragruntDependency{}
			err := decodeHcl(file, filename, &decoded, evalContext)
			if err != nil {
				slog.Debug("Skipping DependencyBlock decode due to unknown values", "file", filename, "error", err)
			} else {
				output.TerragruntDependencies = decoded.Dependencies

				dependencies := dependencyBlocksToModuleDependencies(decoded.Dependencies)
				if output.Dependencies != nil {
					output.Dependencies.Merge(dependencies)
				} else {
					output.Dependencies = dependencies
				}
			}

		case config.TerragruntFlags:
			decoded := terragruntFlags{}
			err := decodeHcl(file, filename, &decoded, evalContext)
			if err != nil {
				return nil, err
			}
			if decoded.PreventDestroy != nil {
				output.PreventDestroy = decoded.PreventDestroy
			}
			// Skip field removed in terragrunt v0.99.4
			if decoded.IamRole != nil {
				output.IamRole = *decoded.IamRole
			}

		case config.TerragruntVersionConstraints:
			decoded := terragruntVersionConstraints{}
			err := decodeHcl(file, filename, &decoded, evalContext)
			if err != nil {
				return nil, err
			}
			if decoded.TerragruntVersionConstraint != nil {
				output.TerragruntVersionConstraint = *decoded.TerragruntVersionConstraint
			}
			if decoded.TerraformVersionConstraint != nil {
				output.TerraformVersionConstraint = *decoded.TerraformVersionConstraint
			}
			if decoded.TerraformBinary != nil {
				output.TerraformBinary = *decoded.TerraformBinary
			}

		case config.RemoteStateBlock:
			// Skip remote state parsing - the types are now internal to terragrunt
			// and digger does not use remote state information for project discovery
			slog.Debug("Skipping RemoteStateBlock parsing - not needed for project discovery")

		default:
			return nil, InvalidPartialBlockName{decode}
		}
	}

	// If this file includes another, parse and merge the partial blocks.
	if len(contextExtensions.TrackInclude.CurrentList) > 0 {
		cfg, err := handleIncludePartial(&output, contextExtensions.TrackInclude, terragruntOptions, decodeList)
		if err != nil {
			return nil, err
		}
		cfg.ProcessedIncludes = contextExtensions.TrackInclude.CurrentMap
		return cfg, nil
	}
	return &output, nil
}

var terragruntConfigCache = NewTerragruntConfigCache()

func TerragruntConfigFromPartialConfigString(
	configString string,
	terragruntOptions *options.TerragruntOptions,
	includeFromChild *config.IncludeConfig,
	filename string,
	decodeList []config.PartialDecodeSectionType,
) (*config.TerragruntConfig, error) {
	if terragruntOptions.UsePartialParseConfigCache {
		var cacheKey = fmt.Sprintf("%#v-%#v-%#v-%#v", filename, configString, includeFromChild, decodeList)
		var cfg, found = terragruntConfigCache.Get(cacheKey)

		if !found {
			slog.Debug("Cache miss for partial parsing", "filename", filename)
			tgConfig, err := PartialParseConfigString(configString, terragruntOptions, includeFromChild, filename, decodeList)
			if err != nil {
				return nil, err
			}
			cfg = *tgConfig
			terragruntConfigCache.Put(cacheKey, cfg)
		} else {
			slog.Debug("Cache hit for partial parsing", "filename", filename)
		}

		return &cfg, nil
	} else {
		return PartialParseConfigString(configString, terragruntOptions, includeFromChild, filename, decodeList)
	}
}

func PartialParseConfigFile(
	filename string,
	terragruntOptions *options.TerragruntOptions,
	include *config.IncludeConfig,
	decodeList []config.PartialDecodeSectionType,
) (*config.TerragruntConfig, error) {
	configBytes, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	configString := string(configBytes)

	cfg, err := TerragruntConfigFromPartialConfigString(configString, terragruntOptions, include, filename, decodeList)
	if err != nil {
		return nil, err
	}

	return cfg, nil
}
