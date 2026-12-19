package ratchet

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"strings"

	"github.com/uudashr/gocognit"

	"github.com/aaldebs99/doppler/tools/xtask/internal/report"
)

// `ratchet complexity`: cognitive complexity caps, measured by gocognit.
//
// Two caps, both inclusive:
//   - per function: cognitive complexity <= MaxFunction;
//   - per file: the SUM of its functions' cognitive complexity <= MaxFile.
//
// Every listed .go file is measured, _test.go files included: a test nobody can follow is a test
// nobody dares change. Function literals count toward the function that contains them, as gocognit
// scores them, and get no key of their own.
//
// The file cap is a SUM, so extracting a helper function in the same file does not lower it.
// Relieving it means moving code into a sibling file.

// MaxFunction is the maximum cognitive complexity of any single function.
const MaxFunction = 25

// MaxFile is the maximum SUM of cognitive complexity across the functions of one file.
const MaxFile = 200

// FunctionExceptions are the functions permitted over MaxFunction, frozen at their exact score.
//
// SHIPS EMPTY. Key format: "path/to/file.go::Func", methods as "path/to/file.go::Type.Method"
// (pointer or not, type parameters dropped). When a file has several functions with the same key
// (several init funcs, say), every one gets a "#N" suffix, the 1-based order of appearance:
// "file.go::init#2". Entry: {Key, Value: <exact score>, Reason: "<why; more than 20
// characters>"}. Lower Value when the function improves; delete the entry when it drops under the
// cap.
var FunctionExceptions []Frozen

// FileExceptions are the files permitted over MaxFile, frozen at their exact summed score.
//
// SHIPS EMPTY. Key: the repo-relative path. Same editing rules as FunctionExceptions.
var FileExceptions []Frozen

const complexityFile = "tools/xtask/internal/ratchet/complexity.go"

var functionWording = wording{
	offenderHeading: fmt.Sprintf("function(s) over the cognitive-complexity cap of %d", MaxFunction),
	unit:            "cognitive",
	list:            "FunctionExceptions",
	file:            complexityFile,
	fix: "Extract pure, unit-testable helpers; flatten nesting with early returns and guard " +
		"clauses; replace flag-driven branching with a switch over a typed enum.",
}

var fileWording = wording{
	offenderHeading: fmt.Sprintf("file(s) over the summed cognitive-complexity cap of %d", MaxFile),
	unit:            "cognitive",
	list:            "FileExceptions",
	file:            complexityFile,
	fix: "The file cap is a SUM over the file's functions, so extracting a helper in the same " +
		"file does not help: move a cohesive group of functions into a sibling file.",
}

// fileMetrics is one measured file, reduced to what the gate needs.
type fileMetrics struct {
	path string
	// functions are (key name, score) in order of appearance.
	functions []scored
}

// scored is one named score: a function within a file, or a fully keyed measurement.
type scored struct {
	key   string
	value int
}

// measure parses one Go file and scores every function declaration with gocognit.
//
// Parsed WITHOUT parser.ParseComments, deliberately: gocognit skips any function whose doc
// comment carries its ignore directive, and with no comments in the AST that directive cannot hide
// a function from this ratchet.
func measure(path string, src []byte) (fileMetrics, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		return fileMetrics{}, err
	}
	metrics := fileMetrics{path: path}
	for _, stat := range gocognit.ComplexityStats(file, fset, nil) {
		metrics.functions = append(metrics.functions, scored{
			key:   methodKey(stat.FuncName),
			value: stat.Complexity,
		})
	}
	return metrics, nil
}

// methodKey turns gocognit's "(T).Name" and "(*T).Name" into "T.Name"; a plain function name is
// returned as is. Go forbids a value and a pointer method of the same name on one type, so
// dropping the "*" loses nothing and keeps the key stable if the receiver kind changes.
func methodKey(name string) string {
	recv, method, ok := strings.Cut(name, ").")
	if !ok || !strings.HasPrefix(recv, "(") {
		return name
	}
	return strings.TrimPrefix(recv[1:], "*") + "." + method
}

// functionKeys are the stable keys of a file's functions: "path::name", with "#N" appended to
// every occurrence of a name that repeats.
func functionKeys(file fileMetrics) []scored {
	total := make(map[string]int, len(file.functions))
	for _, fn := range file.functions {
		total[fn.key]++
	}
	seen := make(map[string]int, len(file.functions))
	keys := make([]scored, 0, len(file.functions))
	for _, fn := range file.functions {
		key := file.path + "::" + fn.key
		if total[fn.key] > 1 {
			seen[fn.key]++
			key = fmt.Sprintf("%s#%d", key, seen[fn.key])
		}
		keys = append(keys, scored{key: key, value: fn.value})
	}
	return keys
}

// Complexity runs `ratchet complexity` over the listed files of fsys.
func Complexity(fsys fs.FS, files []string) (*report.Report, error) {
	return checkComplexity(fsys, files, FunctionExceptions, FileExceptions, MinScanned)
}

func checkComplexity(
	fsys fs.FS, files []string, functionExceptions, fileExceptions []Frozen, minScanned int,
) (*report.Report, error) {
	// The floor counts read files, parsable or not: an unparsable one fails the gate on its own.
	sources, err := goSources(fsys, files, minScanned)
	if err != nil {
		return nil, err
	}
	functions := make(map[string]int)
	totals := make(map[string]int)
	var unparsed []string
	for _, src := range sources {
		metrics, err := measure(src.path, src.content)
		if err != nil {
			unparsed = append(unparsed, err.Error())
			continue
		}
		totals[src.path] = 0
		for _, fn := range functionKeys(metrics) {
			functions[fn.key] = fn.value
			totals[src.path] += fn.value
		}
	}
	rep := report.New("ratchet complexity", fmt.Sprintf(
		"%d file(s), %d function(s) analyzed; none over %d per function or %d per file",
		len(totals), len(functions), MaxFunction, MaxFile))
	rep.Push("file(s) go/parser could not parse", unparsed,
		"An unparsed file is an unmeasured file. Make it compile (`go vet` on its package names "+
			"the problem).")
	render(Evaluate(MaxFunction, functions, functionExceptions), functionWording, rep)
	render(Evaluate(MaxFile, totals, fileExceptions), fileWording, rep)
	return rep, nil
}
