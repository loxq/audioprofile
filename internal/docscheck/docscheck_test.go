package docscheck

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/loxq/audioprofile"
	"github.com/loxq/audioprofile/config"
)

const (
	root   = "../.."
	module = "github.com/loxq/audioprofile"
)

// ---------------------------------------------------------------- reading the Markdown files

type block struct {
	file string // path relative to the root
	line int    // line of the opening fence (1 = first line of the file)
	lang string
	body string
	skip bool
}

type mdFile struct {
	path   string // relative to the root, with /
	lines  []string
	blocks []block
	// anchors: headings (outside code blocks), in the form of GitHub anchors
	anchors map[string]bool
}

// slug gives the GitHub anchor of a heading: lowercase, without punctuation, spaces to hyphens.
var notSlug = regexp.MustCompile(`[^\p{L}\p{N}_\- ]`)

func slug(title string) string {
	return strings.ReplaceAll(notSlug.ReplaceAllString(strings.ToLower(strings.TrimSpace(title)), ""), " ", "-")
}

func loadMarkdown(t *testing.T) []*mdFile {
	t.Helper()
	paths := []string{"README.md"}
	docs, err := filepath.Glob(filepath.Join(root, "docs", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(docs)
	for _, d := range docs {
		paths = append(paths, "docs/"+filepath.Base(d))
	}
	examples, err := filepath.Glob(filepath.Join(root, "examples", "*", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(examples)
	for _, e := range examples {
		rel, _ := filepath.Rel(root, e)
		paths = append(paths, filepath.ToSlash(rel))
	}
	var out []*mdFile
	for _, p := range paths {
		data, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		f := &mdFile{path: p, lines: strings.Split(string(data), "\n"), anchors: map[string]bool{}}
		seen := map[string]int{}
		var cur *block
		skipNext := false
		for i, l := range f.lines {
			if strings.HasPrefix(l, "```") {
				if cur == nil {
					cur = &block{file: p, line: i + 1, lang: strings.TrimSpace(strings.TrimPrefix(l, "```")), skip: skipNext}
				} else {
					f.blocks = append(f.blocks, *cur)
					cur = nil
				}
				skipNext = false
				continue
			}
			if cur != nil {
				cur.body += l + "\n"
				continue
			}
			skipNext = strings.TrimSpace(l) == "<!-- doccheck:skip -->"
			if m := regexp.MustCompile(`^#{1,6} (.*)$`).FindStringSubmatch(l); m != nil {
				s := slug(m[1])
				if n := seen[s]; n > 0 { // GitHub numbers duplicate headings
					f.anchors[fmt.Sprintf("%s-%d", s, n)] = true
				} else {
					f.anchors[s] = true
				}
				seen[s]++
			}
		}
		if cur != nil {
			t.Fatalf("%s:%d: code block never closed", p, cur.line)
		}
		out = append(out, f)
	}
	return out
}

// ---------------------------------------------------------------- links

var link = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)\)`)

func TestLinks(t *testing.T) {
	files := loadMarkdown(t)
	byPath := map[string]*mdFile{}
	for _, f := range files {
		byPath[f.path] = f
	}
	checked := 0
	for _, f := range files {
		inFence := false
		for i, l := range f.lines {
			if strings.HasPrefix(l, "```") {
				inFence = !inFence
			}
			if inFence {
				continue
			}
			for _, m := range link.FindAllStringSubmatch(l, -1) {
				target := m[1]
				if strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
					continue
				}
				checked++
				pathPart, anchor, _ := strings.Cut(target, "#")
				dest := f.path
				if pathPart != "" {
					dest = filepath.ToSlash(filepath.Clean(filepath.Join(filepath.Dir(f.path), pathPart)))
				}
				if strings.HasPrefix(dest, "../") {
					t.Errorf("%s:%d: the link %q leaves the repository", f.path, i+1, target)
					continue
				}
				if _, err := os.Stat(filepath.Join(root, dest)); err != nil {
					t.Errorf("%s:%d: the link %q points to a missing file (%s)", f.path, i+1, target, dest)
					continue
				}
				if anchor == "" {
					continue
				}
				md, ok := byPath[dest]
				if !ok {
					continue // anchor in something other than one of our Markdown files (a line of code, for example)
				}
				if !md.anchors[anchor] {
					t.Errorf("%s:%d: the link %q points to an anchor missing from %s", f.path, i+1, target, dest)
				}
			}
		}
	}
	if checked < 50 {
		t.Errorf("only %d links checked: the extraction no longer works?", checked)
	}
}

// ---------------------------------------------------------------- Go blocks

// known gives, for the packages that a fragment can cite without importing, the import path.
var known = map[string]string{
	"audioprofile": module,
	"config":       module + "/config",
	"fx":           module + "/fx",
	"live":         module + "/live",
	"panel":        module + "/panel",
	"io":           "io",
	"os":           "os",
	"log":          "log",
	"fmt":          "fmt",
	"time":         "time",
	"bytes":        "bytes",
	"strings":      "strings",
	"http":         "net/http",
}

type checker struct {
	fset *token.FileSet
	imp  types.Importer
}

func newChecker(t *testing.T) *checker {
	t.Helper()
	cgo := build.Default.CgoEnabled
	build.Default.CgoEnabled = false // the source importer does not need cgo, and it would be slow with it
	t.Cleanup(func() { build.Default.CgoEnabled = cgo })
	fset := token.NewFileSet()
	return &checker{fset: fset, imp: importer.ForCompiler(fset, "source", nil)}
}

// tolerated: errors ignored in a fragment, which is not a program (unused variables and imports).
func tolerated(msg string) bool {
	return strings.Contains(msg, "declared and not used") || strings.Contains(msg, "imported and not used")
}

// check verifies that a source file compiles; lenient tolerates unused variables and imports.
// The line numbers of the errors are shifted by offset.
func (c *checker) check(src string, lenient bool, offset int) []string {
	f, err := parser.ParseFile(c.fset, "snippet.go", src, 0)
	if err != nil {
		return []string{shiftLines(err.Error(), offset)}
	}
	var errs []string
	conf := types.Config{
		Importer: c.imp,
		Error: func(err error) {
			if lenient && tolerated(err.Error()) {
				return
			}
			errs = append(errs, shiftLines(err.Error(), offset))
		},
	}
	conf.Check("snippet", c.fset, []*ast.File{f}, nil)
	return errs
}

var lineRef = regexp.MustCompile(`snippet\.go:(\d+):(\d+):?`)

// shiftLines rewrites "snippet.go:line:column:" as "line L, column C of the block:" with L relative to the block.
func shiftLines(msg string, offset int) string {
	return lineRef.ReplaceAllStringFunc(msg, func(s string) string {
		var line, col int
		fmt.Sscanf(s, "snippet.go:%d:%d", &line, &col)
		return fmt.Sprintf("line %d, column %d of the block:", line-offset, col)
	})
}

// wrapFragment wraps statements in a function, with the imports they cite and the variables
// that the documentation assumes given (src, in, out). Returns the source and the number of lines added before the block.
func wrapFragment(body string) (string, int) {
	var imports []string
	for name, path := range known {
		if regexp.MustCompile(`\b` + name + `\.`).MatchString(body) {
			imports = append(imports, path)
		}
	}
	imports = append(imports, "io")
	sort.Strings(imports)
	var b strings.Builder
	b.WriteString("package p\n\nimport (\n")
	last := ""
	for _, p := range imports {
		if p != last {
			fmt.Fprintf(&b, "\t%q\n", p)
		}
		last = p
	}
	b.WriteString(")\n\nfunc _() {\n\tvar src, in io.Reader\n\tvar out io.Writer\n\t_, _, _ = src, in, out\n\t{\n")
	offset := strings.Count(b.String(), "\n")
	b.WriteString(body)
	b.WriteString("\n\t}\n}\n")
	return b.String(), offset
}

// parseDecls tries to read the block as top-level declarations (signatures without a body, types).
func (c *checker) parseDecls(body string) (*ast.File, bool) {
	f, err := parser.ParseFile(token.NewFileSet(), "decls.go", "package p\n"+body, 0)
	if err != nil {
		return nil, false
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				return nil, false
			}
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				return nil, false
			}
		}
	}
	return f, len(f.Decls) > 0
}

// ---------------------------------------------------------------- declarations of the code

func exprs(e ast.Expr) string { return types.ExprString(e) }

// fieldList flattens a list of parameters or fields: "a, b int" becomes "a int, b int".
func fieldList(fl *ast.FieldList) string {
	if fl == nil {
		return ""
	}
	var parts []string
	for _, f := range fl.List {
		if len(f.Names) == 0 {
			parts = append(parts, exprs(f.Type))
			continue
		}
		for _, n := range f.Names {
			parts = append(parts, n.Name+" "+exprs(f.Type))
		}
	}
	return strings.Join(parts, ", ")
}

func funcKey(fd *ast.FuncDecl) string {
	if fd.Recv != nil && len(fd.Recv.List) > 0 {
		t := exprs(fd.Recv.List[0].Type)
		return strings.TrimPrefix(t, "*") + "." + fd.Name.Name
	}
	return fd.Name.Name
}

func funcSig(fd *ast.FuncDecl) string {
	var b strings.Builder
	if fd.Recv != nil {
		fmt.Fprintf(&b, "(%s) ", fieldList(fd.Recv))
	}
	fmt.Fprintf(&b, "%s(%s)", fd.Name.Name, fieldList(fd.Type.Params))
	if fd.Type.Results != nil {
		fmt.Fprintf(&b, " (%s)", fieldList(fd.Type.Results))
	}
	return b.String()
}

// code gathers the declarations of the root package.
type code struct {
	funcs  map[string]string // key → signature
	types  map[string]string // name → description (fields of a struct, or underlying type)
	values map[string]bool   // constants and variables
}

func typeDesc(ts *ast.TypeSpec) string {
	if st, ok := ts.Type.(*ast.StructType); ok {
		return "struct{" + fieldList(st.Fields) + "}"
	}
	return exprs(ts.Type)
}

func loadCode(t *testing.T) *code {
	t.Helper()
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, root, func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	c := &code{funcs: map[string]string{}, types: map[string]string{}, values: map[string]bool{}}
	for _, pkg := range pkgs {
		for _, f := range pkg.Files {
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					c.funcs[funcKey(d)] = funcSig(d)
				case *ast.GenDecl:
					for _, s := range d.Specs {
						switch s := s.(type) {
						case *ast.TypeSpec:
							c.types[s.Name.Name] = typeDesc(s)
						case *ast.ValueSpec:
							for _, n := range s.Names {
								c.values[n.Name] = true
							}
						}
					}
				}
			}
		}
	}
	if len(c.funcs) < 100 {
		t.Fatalf("only %d functions read in %s: the code loading no longer works?", len(c.funcs), root)
	}
	return c
}

// checkDecls compares the declarations shown by a block with those of the code.
func (c *code) checkDecls(f *ast.File) []string {
	var errs []string
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			real, ok := c.funcs[funcKey(d)]
			switch {
			case !ok:
				errs = append(errs, fmt.Sprintf("the function %s does not exist in the code", funcKey(d)))
			case real != funcSig(d):
				errs = append(errs, fmt.Sprintf("signature of %s:\n    doc:  %s\n    code: %s", funcKey(d), funcSig(d), real))
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					real, ok := c.types[s.Name.Name]
					switch {
					case !ok:
						errs = append(errs, fmt.Sprintf("the type %s does not exist in the code", s.Name.Name))
					case real != typeDesc(s):
						errs = append(errs, fmt.Sprintf("type %s :\n    doc  : %s\n    code : %s", s.Name.Name, typeDesc(s), real))
					}
				case *ast.ValueSpec:
					for _, n := range s.Names {
						if !c.values[n.Name] {
							errs = append(errs, fmt.Sprintf("the constant or variable %s does not exist in the code", n.Name))
						}
					}
				}
			}
		}
	}
	return errs
}

func TestGoSnippets(t *testing.T) {
	files := loadMarkdown(t)
	real := loadCode(t)
	c := newChecker(t)
	n := 0
	for _, f := range files {
		for _, b := range f.blocks {
			if b.lang != "go" || b.skip {
				continue
			}
			n++
			name := fmt.Sprintf("%s:%d", b.file, b.line)
			t.Run(name, func(t *testing.T) {
				body := strings.TrimSpace(b.body)
				switch {
				case strings.HasPrefix(body, "package "):
					for _, e := range c.check(b.body, false, 0) {
						t.Errorf("%s: %s", name, e)
					}
				default:
					if decls, ok := c.parseDecls(b.body); ok {
						for _, e := range real.checkDecls(decls) {
							t.Errorf("%s: %s", name, e)
						}
						return
					}
					src, offset := wrapFragment(b.body)
					for _, e := range c.check(src, true, offset) {
						t.Errorf("%s: %s", name, e)
					}
				}
			})
		}
	}
	if n < 20 {
		t.Errorf("only %d Go blocks checked: the extraction no longer works?", n)
	}
}

// ---------------------------------------------------------------- YAML

func TestYAMLBlocks(t *testing.T) {
	n := 0
	for _, f := range loadMarkdown(t) {
		for _, b := range f.blocks {
			if b.lang != "yaml" || b.skip {
				continue
			}
			n++
			c, err := config.Parse(strings.NewReader(b.body))
			if err != nil {
				t.Errorf("%s:%d: %v", b.file, b.line, err)
				continue
			}
			if err := c.Validate(44100); err != nil {
				t.Errorf("%s:%d: %v", b.file, b.line, err)
			}
		}
	}
	if n == 0 {
		t.Error("no YAML block found: the extraction no longer works?")
	}
}

// The example file is valid, and every profile, amp and effect it names exists.
func TestExampleConfig(t *testing.T) {
	c, err := config.Load(filepath.Join(root, "audioprofile.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(44100); err != nil {
		t.Error(err)
	}
	if names := c.ProfileNames(); len(names) <= len(audioprofile.Profiles()) {
		t.Errorf("the example file must define at least one new profile: %v", names)
	}
}
