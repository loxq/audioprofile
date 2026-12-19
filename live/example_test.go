package live_test

import (
	"bytes"
	"fmt"
	"io"

	"github.com/loxq/audioprofile/live"
)

func ExamplePipeline_Build() {
	// the requested chain: a profile, then effects in the fx.Parse format
	pl := live.Pipeline{
		Profile: "rock", Intensity: 1, Rate: 44100, Channels: 2,
		FX: []string{"delay:time=300"},
	}
	build, err := pl.Build(nil) // nil: the default values (otherwise, a *config.Config)
	fmt.Println(err)

	in := make([]byte, 4*44100) // one second of stereo
	out, _ := io.ReadAll(build(bytes.NewReader(in)))
	fmt.Println(len(out) == len(in))
	// Output:
	// <nil>
	// true
}

func ExamplePipeline_Build_error() {
	// an invalid chain is refused before touching the stream
	pl := live.Pipeline{Profile: "rock", Intensity: 1, Rate: 44100, Channels: 2, FX: []string{"reverb:room=3"}}
	_, err := pl.Build(nil)
	fmt.Println(err)
	// Output: fx reverb: room must be in [0, 1] (got 3)
}
