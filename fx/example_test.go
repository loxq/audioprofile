package fx_test

import (
	"bytes"
	"fmt"
	"io"

	"github.com/loxq/audioprofile/fx"
)

func ExampleParse() {
	// an effect by its name, with parameters in key=value format; those not given take their default
	e, err := fx.Parse("delay:time=300,feedback=0.4", nil)
	fmt.Println(err, e.Def.Name, e.Vals["time"], e.Vals["feedback"], e.Vals["mix"])
	// Output: <nil> delay 300 0.4 0.3
}

func ExampleEffect_Validate() {
	// Parse only accepts names and numbers; the bounds are checked with Validate
	e, _ := fx.Parse("reverb:room=1.5", nil)
	fmt.Println(e.Validate(44100, 2))
	// Output: fx reverb: room must be in [0, 1] (got 1.5)
}

func ExampleEffect_Apply() {
	e, _ := fx.Parse("lpf:freq=2000,order=4", nil) // a low-pass
	if err := e.Validate(44100, 2); err != nil {
		panic(err)
	}

	in := make([]byte, 4*1000) // 1000 stereo frames
	out, _ := io.ReadAll(e.Apply(bytes.NewReader(in), 44100, 2))
	fmt.Println(len(out) == len(in))
	// Output: true
}

func ExampleNew() {
	// without going through text: named values, and default values that come from elsewhere
	// (the settings file, for example)
	defaults := map[string]map[string]float64{"hpf": {"freq": 80}}

	e, err := fx.New("hpf", nil, defaults) // freq is required, but someone gave it
	fmt.Println(err, e.Vals["freq"], e.Vals["order"])

	_, err = fx.New("hpf", nil, nil) // nobody gave it
	fmt.Println(err)
	// Output:
	// <nil> 80 2
	// fx hpf: parameter "freq" is required (example: hpf:freq=...)
}

func ExampleNames() {
	fmt.Println(fx.Names()[:4])
	// Output: [hpf lpf parcomp lofi]
}
