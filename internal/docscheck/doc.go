// Package docscheck contains only tests: it checks that the documentation (README.md, docs/ and the READMEs of the
// examples) does not lie.
//
//   - all relative links point to a file that exists, and all anchors to a heading that exists;
//   - every Go code block compiles (complete program or fragment);
//   - every shown declaration (function signature, settings type) is identical to the one in the code;
//   - the YAML blocks are valid configurations, as is the example file.
//
// A block that must not be checked is marked with a <!-- doccheck:skip --> line just before its opening.
package docscheck
