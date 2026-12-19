package live

import (
	"math"

	"github.com/loxq/audioprofile/fx"
	"github.com/loxq/audioprofile/panel"
)

// fxSchemas describes the effects of the registry to the page: parameters, default values, slider ranges.
func fxSchemas() []panel.FXSchema {
	var out []panel.FXSchema
	for _, d := range fx.Defs() {
		fs := panel.FXSchema{Name: d.Name, Doc: d.Doc}
		for _, p := range d.Params {
			f := panel.NumField(p.Key, p.Key, p.Unit, p.Min, p.Max, p.Default, p.Log, p.Int)
			f.Bool = p.Bool
			f.Required, f.Doc = p.Required, p.Doc
			if p.Required { // an effect added from the panel must be valid: audible starting value
				f.Def = math.Min(math.Max(1000, p.Min), p.Max)
			}
			fs.Params = append(fs.Params, f)
		}
		out = append(out, fs)
	}
	return out
}
