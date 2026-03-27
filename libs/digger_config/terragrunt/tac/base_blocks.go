package tac

import (
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/gruntwork-io/go-commons/errors"
	"github.com/gruntwork-io/terragrunt/pkg/config"
	"github.com/gruntwork-io/terragrunt/pkg/options"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/gocty"
)

const (
	multipleBlockDetailFmt = "Terragrunt currently does not support multiple %[1]s blocks in a single config. Consolidate to a single %[1]s block."
)

const (
	badIdentifierDetail = "A name must start with a letter and may contain only letters, digits, underscores, and dashes."
)

// maxIter is the maximum number of iterations for evaluating locals
const maxIter = 1000

// MaxIterError is returned when locals evaluation exceeds maximum iterations
type MaxIterError struct{}

func (err MaxIterError) Error() string {
	return "maximum iterations exceeded while evaluating locals"
}

// CouldNotEvaluateAllLocalsError is returned when not all locals could be evaluated
type CouldNotEvaluateAllLocalsError struct{}

func (err CouldNotEvaluateAllLocalsError) Error() string {
	return "could not evaluate all locals"
}

// getLocalName takes a variable reference encoded as a HCL tree traversal that is rooted at the name `local` and
// returns the underlying variable lookup on the local map.
func getLocalName(traversal hcl.Traversal) string {
	if traversal.IsRelative() {
		return ""
	}

	if traversal.RootName() != "local" {
		return ""
	}

	split := traversal.SimpleSplit()
	for _, relRaw := range split.Rel {
		switch rel := relRaw.(type) {
		case hcl.TraverseAttr:
			return rel.Name
		default:
			continue
		}
	}
	return ""
}

// canEvaluateLocals determines if the local expression can be evaluated.
func canEvaluateLocals(expression hcl.Expression,
	evaluatedLocals map[string]cty.Value,
) (bool, string) {
	vars := expression.Variables()
	if len(vars) == 0 {
		return true, ""
	}

	for _, var_ := range vars {
		if var_.IsRelative() {
			reason := "You've reached an impossible condition and is almost certainly a bug in terragrunt. Please open an issue at github.com/gruntwork-io/terragrunt with this message and the contents of your terragrunt.hcl file that caused this."
			return false, reason
		}

		rootName := var_.RootName()

		if rootName == "include" {
			continue
		}

		if rootName != "local" {
			reason := fmt.Sprintf(
				"Can't evaluate expression at %s: you can only reference other local variables here, but it looks like you're referencing something else (%s is not defined)",
				expression.Range(),
				rootName,
			)
			return false, reason
		}

		localName := getLocalName(var_)
		if localName == "" {
			reason := fmt.Sprintf(
				"Can't evaluate expression at %s because local var name can not be determined.",
				expression.Range(),
			)
			return false, reason
		}

		_, hasEvaluated := evaluatedLocals[localName]
		if !hasEvaluated {
			reason := fmt.Sprintf(
				"Can't evaluate expression at %s because local reference '%s' is not evaluated. Either it is not ready yet in the current pass, or there was an error evaluating it in an earlier stage.",
				expression.Range(),
				localName,
			)
			return false, reason
		}
	}

	return true, ""
}

func generateTypeFromValuesMap(valMap map[string]cty.Value) cty.Type {
	outType := map[string]cty.Type{}
	for k, v := range valMap {
		outType[k] = v.Type()
	}
	return cty.Object(outType)
}

func convertValuesMapToCtyVal(valMap map[string]cty.Value) (cty.Value, error) {
	valMapAsCty := cty.NilVal
	if len(valMap) > 0 {
		var err error
		valMapAsCty, err = gocty.ToCtyValue(valMap, generateTypeFromValuesMap(valMap))
		if err != nil {
			return valMapAsCty, errors.WithStackTrace(err)
		}
	}
	return valMapAsCty, nil
}

// slogDiagnosticWriter implements hcl.DiagnosticWriter by writing to slog
type slogDiagnosticWriter struct {
	writer io.Writer
}

func (w *slogDiagnosticWriter) WriteDiagnostic(diag *hcl.Diagnostic) error {
	slog.Error("HCL diagnostic", "summary", diag.Summary, "detail", diag.Detail)
	return nil
}

func (w *slogDiagnosticWriter) WriteDiagnostics(diags hcl.Diagnostics) error {
	for _, diag := range diags {
		w.WriteDiagnostic(diag)
	}
	return nil
}

func getDiagnosticsWriter(_ *hclparse.Parser) hcl.DiagnosticWriter {
	return &slogDiagnosticWriter{}
}

func attemptEvaluateLocals(
	terragruntOptions *options.TerragruntOptions,
	filename string,
	locals []*Local,
	evaluatedLocals map[string]cty.Value,
	contextExtensions *EvalContextExtensions,
	diagsWriter hcl.DiagnosticWriter,
) (unevaluatedLocals []*Local, newEvaluatedLocals map[string]cty.Value, evaluated bool, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = errors.WithStackTrace(
				PanicWhileParsingConfig{
					RecoveredValue: recovered,
					ConfigFile:     filename,
				},
			)
		}
	}()

	localsAsCtyVal, err := convertValuesMapToCtyVal(evaluatedLocals)
	if err != nil {
		slog.Error("Could not convert evaluated locals to the execution context", "filename", filename)
		return nil, evaluatedLocals, false, err
	}
	contextExtensions.Locals = &localsAsCtyVal

	evalCtx, err := CreateTerragruntEvalContext(*contextExtensions, filename, terragruntOptions)
	if err != nil {
		slog.Error("Could not convert include to the execution context", "filename", filename)
		return nil, evaluatedLocals, false, err
	}

	evalCtx.Functions[config.FuncNameSopsDecryptFile] = wrapStringSliceToStringAsFuncImpl(NoopSopsDecryptFile, contextExtensions.TrackInclude, terragruntOptions)
	evalCtx.Functions[config.FuncNameGetEnv] = wrapStringSliceToStringAsFuncImpl(NoopGetEnv, contextExtensions.TrackInclude, terragruntOptions)

	newlyEvaluatedLocalNames := []string{}

	unevaluatedLocals = []*Local{}
	evaluated = false
	newEvaluatedLocals = map[string]cty.Value{}
	for key, val := range evaluatedLocals {
		newEvaluatedLocals[key] = val
	}
	for _, local := range locals {
		localEvaluated, _ := canEvaluateLocals(local.Expr, evaluatedLocals)
		if localEvaluated {
			evaluatedVal, diags := local.Expr.Value(evalCtx)
			if diags.HasErrors() {
				err := diagsWriter.WriteDiagnostics(diags)
				if err != nil {
					return nil, nil, false, errors.WithStackTrace(err)
				}
				return nil, evaluatedLocals, false, errors.WithStackTrace(diags)
			}
			newEvaluatedLocals[local.Name] = evaluatedVal
			newlyEvaluatedLocalNames = append(newlyEvaluatedLocalNames, local.Name)
			evaluated = true
		} else {
			unevaluatedLocals = append(unevaluatedLocals, local)
		}
	}

	slog.Debug("Evaluated locals",
		"evaluated", len(newlyEvaluatedLocalNames),
		"remaining", len(unevaluatedLocals),
		"names", strings.Join(newlyEvaluatedLocalNames, ", "),
	)
	return unevaluatedLocals, newEvaluatedLocals, evaluated, nil
}

func decodeLocalsBlock(localsBlock *hcl.Block) ([]*Local, hcl.Diagnostics) {
	attrs, diags := localsBlock.Body.JustAttributes()
	if len(attrs) == 0 {
		return nil, diags
	}

	locals := make([]*Local, 0, len(attrs))
	for name, attr := range attrs {
		if !hclsyntax.ValidIdentifier(name) {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Invalid local value name",
				Detail:   badIdentifierDetail,
				Subject:  &attr.NameRange,
			})
		}

		locals = append(locals, &Local{
			Name: name,
			Expr: attr.Expr,
		})
	}
	return locals, diags
}

func getBlock(hclFile *hcl.File, name string, isMultipleAllowed bool) ([]*hcl.Block, hcl.Diagnostics) {
	catalogSchema := &hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{
			{Type: name},
		},
	}
	parsed, _, diags := hclFile.Body.PartialContent(catalogSchema)
	extractedBlocks := []*hcl.Block{}
	for _, block := range parsed.Blocks {
		if block.Type == name {
			extractedBlocks = append(extractedBlocks, block)
		}
	}

	if len(extractedBlocks) > 1 && !isMultipleAllowed {
		diags = append(diags, &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  fmt.Sprintf("Multiple %s block", name),
			Detail:   fmt.Sprintf(multipleBlockDetailFmt, name),
		})
		return nil, diags
	}

	return extractedBlocks, diags
}

func evaluateLocalsBlock(
	terragruntOptions *options.TerragruntOptions,
	parser *hclparse.Parser,
	hclFile *hcl.File,
	filename string,
	contextExtensions *EvalContextExtensions,
) (map[string]cty.Value, error) {
	diagsWriter := getDiagnosticsWriter(parser)

	localsBlock, diags := getBlock(hclFile, "locals", false)
	if diags.HasErrors() {
		err := diagsWriter.WriteDiagnostics(diags)
		if err != nil {
			return nil, errors.WithStackTrace(err)
		}
		return nil, errors.WithStackTrace(diags)
	}
	if len(localsBlock) == 0 {
		slog.Debug("Did not find any locals block: skipping evaluation.")
		return nil, nil
	}

	slog.Debug("Found locals block: evaluating the expressions.")

	locals, diags := decodeLocalsBlock(localsBlock[0])
	if diags.HasErrors() {
		slog.Error("Encountered error while decoding locals block into name expression pairs.")
		err := diagsWriter.WriteDiagnostics(diags)
		if err != nil {
			return nil, errors.WithStackTrace(err)
		}
		return nil, errors.WithStackTrace(diags)
	}

	evaluatedLocals := map[string]cty.Value{}
	evaluated := true
	for iterations := 0; len(locals) > 0 && evaluated; iterations++ {
		if iterations > maxIter {
			return nil, errors.WithStackTrace(MaxIterError{})
		}

		var err error
		locals, evaluatedLocals, evaluated, err = attemptEvaluateLocals(
			terragruntOptions,
			filename,
			locals,
			evaluatedLocals,
			contextExtensions,
			diagsWriter,
		)
		if err != nil {
			slog.Error("Encountered error while evaluating locals", "filename", filename)
			return nil, err
		}
	}
	if len(locals) > 0 {
		slog.Error("Not all locals could be evaluated")
		for _, local := range locals {
			_, reason := canEvaluateLocals(local.Expr, evaluatedLocals)
			slog.Error("unevaluated local", "name", local.Name, "reason", reason)
		}
		return nil, errors.WithStackTrace(CouldNotEvaluateAllLocalsError{})
	}

	return evaluatedLocals, nil
}

func getTrackInclude(
	terragruntIncludeList []config.IncludeConfig,
	includeFromChild *config.IncludeConfig,
	terragruntOptions *options.TerragruntOptions,
) (*config.TrackInclude, error) {
	includedPaths := []string{}
	terragruntIncludeMap := make(map[string]config.IncludeConfig, len(terragruntIncludeList))
	for _, tgInc := range terragruntIncludeList {
		includedPaths = append(includedPaths, tgInc.Path)
		terragruntIncludeMap[tgInc.Name] = tgInc
	}

	hasInclude := len(terragruntIncludeList) > 0
	var trackInc config.TrackInclude
	switch {
	case hasInclude && includeFromChild != nil:
		err := errors.WithStackTrace(config.TooManyLevelsOfInheritanceError{
			ConfigPath:             terragruntOptions.TerragruntConfigPath,
			FirstLevelIncludePath:  includeFromChild.Path,
			SecondLevelIncludePath: strings.Join(includedPaths, ","),
		})
		return nil, err
	case hasInclude && includeFromChild == nil:
		trackInc = config.TrackInclude{
			CurrentList: terragruntIncludeList,
			CurrentMap:  terragruntIncludeMap,
			Original:    nil,
		}
	case !hasInclude:
		trackInc = config.TrackInclude{
			CurrentList: terragruntIncludeList,
			CurrentMap:  terragruntIncludeMap,
			Original:    includeFromChild,
		}
	}
	return &trackInc, nil
}

func decodeAsTerragruntInclude(
	file *hcl.File,
	filename string,
	evalContext *hcl.EvalContext,
) ([]config.IncludeConfig, error) {
	tgInc := terragruntIncludeMultiple{}
	if err := decodeHcl(file, filename, &tgInc, evalContext); err != nil {
		return nil, err
	}

	return tgInc.Include, nil
}

func DecodeBaseBlocks(
	terragruntOptions *options.TerragruntOptions,
	parser *hclparse.Parser,
	hclFile *hcl.File,
	filename string,
	includeFromChild *config.IncludeConfig,
	decodeList []config.PartialDecodeSectionType,
) (*EvalContextExtensions, error) {
	contextExtensions := &EvalContextExtensions{PartialParseDecodeList: decodeList}

	// When evaluating an included config, use the child's path for eval context
	// so that functions like find_in_parent_folders search from the child's directory,
	// matching real terragrunt behavior.
	evalContextFilename := filename
	if includeFromChild != nil && terragruntOptions.TerragruntConfigPath != "" {
		evalContextFilename = terragruntOptions.TerragruntConfigPath
	}
	evalContext, err := CreateTerragruntEvalContext(*contextExtensions, evalContextFilename, terragruntOptions)
	if err != nil {
		return nil, err
	}

	terragruntIncludeList, err := decodeAsTerragruntInclude(
		hclFile,
		filename,
		evalContext,
	)
	if err != nil {
		slog.Error("decodeAsTerragruntInclude2", "err", err)
		return nil, err
	}

	contextExtensions.TrackInclude, err = getTrackInclude(terragruntIncludeList, includeFromChild, terragruntOptions)
	if err != nil {
		return nil, err
	}

	locals, err := evaluateLocalsBlock(
		terragruntOptions,
		parser,
		hclFile,
		evalContextFilename,
		contextExtensions,
	)
	if err != nil {
		slog.Error("evaluateLocalsBlock", "err", err)
		return nil, err
	}

	localsAsCtyVal, err := convertValuesMapToCtyVal(locals)
	if err != nil {
		slog.Error("convertValuesMapToCtyVal", "err", err)
		return nil, err
	}
	contextExtensions.Locals = &localsAsCtyVal

	return contextExtensions, nil
}
