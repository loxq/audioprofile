package config_test

import (
	"fmt"
	"strings"

	"github.com/loxq/audioprofile/config"
)

func ExampleParse() {
	// what the file does not specify keeps its default value: here, only the ratio of the rock compressor changes
	c, err := config.Parse(strings.NewReader(`
profiles:
  rock:
    compression: {ratio: 6}
`))
	rock, _ := c.Profile("rock")
	fmt.Println(err, rock.Compression.Ratio, rock.Compression.ThresholdDB, len(rock.Bands))
	// Output: <nil> 6 -20 4
}

func ExampleConfig_Profile() {
	// nil is the empty configuration: the predefined profiles, as they are
	var none *config.Config
	rock, ok := none.Profile("rock")
	fmt.Println(ok, rock.Compression.Ratio)

	_, ok = none.Profile("metal")
	fmt.Println(ok)
	// Output:
	// true 3
	// false
}

func ExampleConfig_Validate() {
	// out-of-bounds values are refused, for all the profiles of the file, used or not
	c, _ := config.Parse(strings.NewReader(`
profiles:
  my-profile:
    bands:
      - {type: peaking, freq: 30000, gain: 3}
`))
	fmt.Println(c.Validate(44100))
	// Output: config: profile "my-profile": bands[0] (peaking): freq must be in ]0, 22050[ Hz (got 30000)
}
