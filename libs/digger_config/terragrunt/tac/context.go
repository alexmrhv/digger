package tac

import (
	"github.com/gruntwork-io/terragrunt/pkg/config"
	"github.com/gruntwork-io/terragrunt/pkg/options"
	"github.com/hashicorp/hcl/v2"
)

// Wrapper around EvalContextExtensions.CreateTerragruntEvalContext to override the sops_decrypt_file function
func CreateTerragruntEvalContext(extensions EvalContextExtensions, filename string, terragruntOptions *options.TerragruntOptions) (*hcl.EvalContext, error) {
	ctx, err := extensions.CreateTerragruntEvalContext(filename, terragruntOptions)
	if err != nil {
		return ctx, err
	}

	// override sops_decrypt_file function
	ctx.Functions[config.FuncNameSopsDecryptFile] = wrapStringSliceToStringAsFuncImpl(NoopSopsDecryptFile, extensions.TrackInclude, terragruntOptions)
	ctx.Functions[config.FuncNameGetEnv] = wrapStringSliceToStringAsFuncImpl(NoopGetEnv, extensions.TrackInclude, terragruntOptions)

	return ctx, nil
}
