# CLAUDE.md

Guidelines for working on this repository. They come from exchanges with the maintainer; when in doubt, they take precedence over default habits.

## The project

**audioprofile is a Go library**, meant to be imported into other Go programs (typically audio streaming): composable audio processing blocks (`io.Reader → io.Reader`), a few presets, and the tooling to tune and debug them. The `audioprofile` command is not the product: it is a test tool built on top of the library.

Consequences to keep in mind with every change:

- **The API is the product.** A name, a signature or an error message is read by developers who do not have our context. No global state, no hidden goroutine, no side effect at import, no writing to stdout/stderr in a package (return errors, or take a `Logf`).
- **Few dependencies.** The root, `fx` and `panel` have none; only `config` pulls in `gopkg.in/yaml.v3`. Do not add any without discussing it. Dependencies go in one direction only: `cmd` → `live` → (`panel`, `config`, `fx`) → root. `panel` does not know what a setting means (that is `live.Tuner`, a `panel.Backend`).
- **Everything is public** (`fx`, `config`, `panel`, `live`): no `internal/` for code, because the project that imports the lib must be able to mount the panel, load a settings file, etc. Only `internal/docscheck`, which contains nothing but documentation tests, is private.
- **The web interface and the CLI follow the library.** When you change the rest of the lib (new block or new effect, parameter added, renamed or removed, bounds, starting values, `config` format), carry the change over to the web panel (`panel`: settings schema, page, meters) and to the `audioprofile` command (options, help, outputs), with their tests and docs. If you choose not to, say so explicitly in the answer.
- The map of the packages is in [README.md](README.md) and [docs/streaming.md](docs/streaming.md).
- **The target use case is a Go → Icecast web radio**: a program that already decodes normalized mp3s, re-encodes and pushes to Icecast, and wants a sound processing stage **between decoder and encoder**. [examples/webradio](examples/webradio/README.md) is the example, tested end to end (with ffmpeg, against a fake Icecast); adapt it when the API of `live`, `panel` or `config` changes, and think of this case (continuous stream between tracks, per-show profile, fixed format) when you design a feature.

## Way of working

- **Warn before changing a behavior.** Any change in what a user observes (audio output, default value, command option, error message, file format, order of stages) is flagged explicitly in the answer, even if it seems minor, and before coding when it is significant. When an instruction contradicts the goal of the project (lived example: putting `config` and `fx` in `internal/` while the lib must be importable), say so and ask before executing.
- **Asking for a decision**: lay out the options with a recommendation, not an exhaustive overview. When the case is complex (several steps, data flows, before/after), attach an **ASCII diagram** in a code block to illustrate it: a small drawing of the case, of what happens today and of what would happen with each option. It is not mandatory: for a simple choice, a sentence is enough.
- **Backward compatibility: not a topic for now.** The project is in development: we rename, delete and restructure freely, without deprecated aliases or compatibility layers. The maintainer will remove this instruction when the situation changes. It does not exempt you from warning (previous point).
- **Before finishing: `gofmt -l .` (must be empty) and `go vet ./...`**, then `go test ./...`. For concurrent code (`Switcher`, `live`, `panel`, `-watch`, `-serve`), add `go test -race` on the packages concerned.
- **Commit without waiting to be asked** as soon as the code is ready: formatted, `go vet` clean, tests green, docs up to date. No commit of work in progress or that does not pass. Look at `git status` first: only what belongs to the change (the `audioprofile` binary at the root is ignored, do not add it). Do not push (`git push`) without being asked.
- **Commit message**: a short subject line in the imperative (English, like the history), then a body that summarizes the changes in a detailed but high-level way: what changes, why, what to know (changed behavior, limits). No list of files and no line-by-line narrative.
- **Language**: everything is in English: documentation, code comments, error messages, command output, panel text, commit messages and identifiers.
- **Temporary files outside the repository** (the session's working directory), never in the tree.

## Code conventions

- A block: `Name(src io.Reader, sampleRate, channels int, settings) io.Reader`, with an `XxxSettings` type whose fields are documented (unit and bounds in the comment). Out-of-bounds values are brought back into their bounds; `NaN` counts as "no effect"; `sampleRate <= 0` returns the stream as is; the output length equals the input length.
- Strict validations (that return an error) live in `config` and `fx`, not in the blocks.
- The error messages of a package do not cite the command's options (`-fx`, `-config`): when they are prefixed, it is by the package name (`fx reverb: …`, `config: …`).
- A default or starting value exists **in a single place**. Lived example: the starting values of the compressor were written in `config` and in the panel schema; they now come from `config.StartCompressor()`, with a consistency test.
- The bounds of the panel sliders (`fx/bounds.go`) and the effect definitions (`fx/fx.go`) go together: a test checks that no parameter has a missing range and that the ends pass validation.

## Tests

The tests rely on synthetic signals and **measure** (gain at a frequency, harmonics, length, bit-for-bit identity) rather than comparing to frozen values. For each new block, the same families of cases recur: identity (zero setting, `NaN`, zero frequency), bounds, exact silence, fragmented reading (byte by byte) identical to a one-block read, length preserved, no clipping, mono/stereo/multichannel.

- **No `time.Sleep` to wait for a result**: wait for a condition with a deadline (`waitFor`). A test that depends on real time is fragile.
- **Explicit units**: frames, samples (frames × channels) and bytes are easily confused. Name them in the variables and the comments of the tests.
- A test that passes the first time is not proof: check with `-v` that it runs, and that it could fail (deliberately break what it protects when that is cheap).
- The table in [docs/tests.md](docs/tests.md) describes what each test file checks: update it along with the tests.

## Documentation

- [README.md](README.md) stays short (quick start, table of blocks, pointers); the detail is in `docs/`, one `##` section per block in [docs/blocks.md](docs/blocks.md).
- A change of behavior or API updates the docs in the same commit.
- **The Go doc is the first thing an importer reads**: `doc.go` at the root (overview) and a package comment for `fx`, `config`, `live`, `panel`. The `Example…` (`example_test.go` files) are tests: their `// Output:` is compared with the actual output. An important block or public function has one; print measured, stable values (rounded, booleans), never raw floats. The helper functions of the examples go in a separate file (`helpers_test.go`) so that pkg.go.dev only shows the useful code.
- **The `internal/docscheck` test keeps the docs honest** (`go test ./internal/docscheck`, ~2 s): links and anchors, compilation of every Go block, signatures and types shown identical to the code, valid YAML blocks. It fails if an example invents a field or if a link breaks: run it after any change to the docs or the API, and fix the docs rather than weakening the test. A deliberately incomplete block is marked `<!-- doccheck:skip -->` just before its opening (keep this rare).
- Never say of a setting or an effect that it "sounds good": the settings are checked **by measurement**, never by ear (this is written in [docs/limits.md](docs/limits.md)). The ear is the maintainer's.

## Pitfalls already met

Real mistakes, so as not to make them again:

- **A field invented in an example** (`ReverbSettings.Room` instead of `RoomSize`): read the type's declaration before writing an example; `internal/docscheck` now catches it.
- **An integer division in a floating-point computation**: `float64(meterSubMs) / 1000` and not `meterSubMs / 1000` with an integer constant (`10 / 1000` is 0). The `Meter` thus measured in steps of a single frame until its window tests failed. Convert the constant to floating point before dividing, and test durations through their effects (a window that must forget in 200 ms).
- **An example never loaded**: the file `audioprofile.example.yaml` announced that you could change only the 1st band of a multiband, while the configuration was refused (a list shorter than the profile was invalid). Every example must be run or validated by a test. When doc and behavior diverge, do not choose alone which to fix: if it is the behavior, warn (here the maintainer decided that unnamed bands keep their starting value).
- **A false statement in the docs** ("only `config` and `cmd` have an external dependency": `live` too, via `config`): every verifiable statement (dependencies, measured values, behaviors) is verified by a command (`go list -deps`, a test), not from memory.
- **Editing scripts that touch the wrong place**: a substring search (`"\tif *ab {"`) also found a nested occurrence and duplicated code. Prefer the edit tool; with a script, check that the pattern is unique (`assert count == 1`) and re-read the result (`git diff`).
- **A test that is wrong because of an assumption about the sound**: a "test" profile that also contained compressor and saturation, while the test expected a plain gain. To isolate a stage, build a profile that has only that stage.
- **A test server that stops before the client arrives** when the input is read faster than real time: feed it in real time.
- **A `pkill -f pattern` that kills its own command** (the pattern is in the shell's command line, and it happens even when you know it): kill by PID or by exact name (`pkill -x name`).
- **What the tests do not cover, say so**: the panel page is tested in a simulated DOM (jsdom, with a fake canvas context that records the calls), which says nothing about its rendering (layout, colors, smoothness). To see it, take a real screenshot: `npm install playwright-core` and `npx playwright-core install chromium` in the session directory, then, without root, `apt-get download libnss3 libnspr4`, `dpkg-deb -x` into a folder and `LD_LIBRARY_PATH` pointing to that folder; run `audioprofile -serve` with a looped track fed in real time, do `page.screenshot()` (large screen, narrow, dark theme) and read the PNG with the image reading tool. A layout not verified this way is reported as such.
