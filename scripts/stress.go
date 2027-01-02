// Copyright 2024 The Kubetail Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build ignore

// Reads the nightly stress run's `go test -json` output and writes the failures
// to failures.json beside it, for the workflow's report job to file as issues.
//
//	go run ../scripts/stress.go -cpu 4 -count 3 -race=true -runner ubuntu-24.04-race-cpu4 stress/stress.json
//
// It also prints them to the log and to $GITHUB_STEP_SUMMARY. It exits 0
// whatever it finds: the workflow fails on go test's own status. With -check,
// it reads no file and only checks the -run pattern, before go test runs.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const workspacePath = "github.com/kubetail-org/kubetail"

// The modules outside go.work, by their directory from the repo root. A
// command for one of their packages runs in the module's directory.
var outsideModules = []string{"local-server"}

// The bounds on a package's output excerpt. The issue body that holds it is
// limited to 65536 characters.
const (
	excerptLines = 80
	excerptBytes = 6000
)

// The test2json fields this reads. A build's events carry ImportPath and no
// Package, and the package's fail event names the build in FailedBuild.
type event struct {
	Action      string
	Package     string
	Test        string
	Output      string
	ImportPath  string
	FailedBuild string
}

// One test failing in this job.
type failure struct {
	Package string `json:"package"`
	Test    string `json:"test"`
	CPU     int    `json:"cpu"`
	Seed    string `json:"seed"`
	Command string `json:"command"`
}

// A package whose test binary's -timeout alarm fired in this job. It is kept
// apart from the package's failures, so a test that failed in one round and
// was running in the round the alarm caught is reported both ways.
type timeout struct {
	Package string `json:"package"`
	CPU     int    `json:"cpu"`
	Seed    string `json:"seed"`
	// The top-level tests running when the alarm fired.
	Running []string `json:"running"`
	Command string   `json:"command"`
}

// A package failing in this job in a way no test's failure explains: a build
// failure, a panic in TestMain, a race found after the last test, a crash of
// the test binary. A package with failing tests has this only for a crash
// that left tests open.
type outside struct {
	Package string `json:"package"`
	CPU     int    `json:"cpu"`
	Seed    string `json:"seed"`
	// Tests started and never finished: those a crash cut short.
	Running []string `json:"running"`
	// The head of the output no finished test holds, and how many lines it
	// leaves out.
	Output  string `json:"output"`
	Omitted int    `json:"omitted"`
	Command string `json:"command"`
}

type report struct {
	Runner   string    `json:"runner"`
	Failures []failure `json:"failures"`
	Timeouts []timeout `json:"timeouts"`
	Outside  []outside `json:"outside"`
}

// One output line, numbered across the package so buffers merge in order.
type line struct {
	seq  int
	text string
}

// The first excerptLines lines of one stream of output, and a count of the
// rest. No excerpt takes more than excerptLines lines from one buffer.
type buffer struct {
	lines []line
	more  int
}

func (b *buffer) add(l line) {
	if len(b.lines) < excerptLines {
		b.lines = append(b.lines, l)
	} else {
		b.more++
	}
}

type pkgState struct {
	seed     string
	timedOut bool
	// The top-level tests the alarm lists as running, whether the list is
	// being read, and the start of an entry go test -json split in parts.
	// The list leaves out paused parallel tests.
	running  map[string]bool
	listing  bool
	entry    string
	failed   bool
	failures []failure
	// Whether a test's own panic ended the test binary. A panic's owner is
	// read from the stack of its goroutine, the first after the panic line:
	// inPanic after that line, inStack within that goroutine.
	testPanicked bool
	inPanic      bool
	inStack      bool
	// Output no running test holds, and that of each test, subtests
	// included, started and not finished. A finished test's output is
	// dropped.
	out   buffer
	open  map[string]*buffer
	build string // the ImportPath of a failed build
}

func main() {
	cpu := flag.Int("cpu", 1, "the -cpu go test ran with")
	count := flag.Int("count", 1, "the -count go test ran with")
	race := flag.Bool("race", true, "whether go test ran with -race")
	runPattern := flag.String("run", "", "the -run pattern go test ran with, if any")
	runner := flag.String("runner", "", "the job's name in the report")
	env := flag.String("env", "", "the variables go test ran under, as shell assignments already quoted, which each command sets")
	check := flag.Bool("check", false, "only check the -run pattern, and read no file")
	flag.Parse()
	if *check {
		if err := checkRun(*runPattern); err != nil {
			fmt.Fprintln(os.Stderr, "stress.go: -run:", err)
			os.Exit(2)
		}
		return
	}
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: go run ../scripts/stress.go [flags] stress.json")
		os.Exit(2)
	}

	if err := run(flag.Arg(0), *runner, *env, *cpu, *count, *race, *runPattern); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(path, runner, env string, cpu, count int, race bool, runPattern string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	r, err := read(in, env, cpu, count, race, runPattern)
	if err != nil {
		return err
	}
	r.Runner = runner

	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "failures.json"), data, 0o644); err != nil {
		return err
	}

	summary := markdown(r)
	fmt.Print(summary)
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := f.WriteString(summary); err != nil {
			return err
		}
	}
	return nil
}

// read folds the event stream into failures.
func read(in io.Reader, env string, cpu, count int, race bool, runPattern string) (report, error) {
	pkgs := map[string]*pkgState{}
	builds := map[string]*buffer{}
	seq := 0
	var order []string
	dec := json.NewDecoder(bufio.NewReader(in))
	for {
		var e event
		if err := dec.Decode(&e); err == io.EOF {
			break
		} else if err != nil {
			return report{}, err
		}
		seq++
		if e.Package == "" {
			if e.Action == "build-output" && e.ImportPath != "" {
				b := builds[e.ImportPath]
				if b == nil {
					b = &buffer{}
					builds[e.ImportPath] = b
				}
				b.add(line{seq, e.Output})
			}
			continue
		}
		p := pkgs[e.Package]
		if p == nil {
			p = &pkgState{running: map[string]bool{}, open: map[string]*buffer{}}
			pkgs[e.Package] = p
			order = append(order, e.Package)
		}

		// The alarm and a panic print under the test that printed last, or
		// under none: not always the test that panicked.
		if e.Action == "output" {
			if strings.HasPrefix(e.Output, "panic: test timed out after ") {
				p.timedOut = true
			} else if strings.Contains(e.Output, "panic: ") {
				// Output with no newline runs into the panic's line.
				p.inPanic, p.inStack = true, false
			} else if p.inPanic {
				// The testing package catches a test's panic, fails the
				// test and panics again from its handler.
				switch {
				case strings.HasPrefix(e.Output, "goroutine "):
					p.inStack = true
				case p.inStack && e.Output == "\n":
					p.inPanic = false
				case p.inStack && strings.HasPrefix(e.Output, "testing.tRunner.func1"):
					p.testPanicked = true
				}
			} else if p.timedOut && e.Output == "\trunning tests:\n" {
				p.listing = true
			} else if p.listing {
				// go test -json splits a long line into several events.
				p.entry += e.Output
				if strings.HasSuffix(p.entry, "\n") {
					if test, ok := runningTest(p.entry); ok {
						p.running[test] = true
					} else {
						p.listing = false
					}
					p.entry = ""
				}
			}
		}
		if e.Test == "" {
			switch e.Action {
			case "output":
				if seed, ok := strings.CutPrefix(e.Output, "-test.shuffle "); ok {
					p.seed = strings.TrimSpace(seed)
				} else if !isSummary(e.Output, e.Package) {
					p.out.add(line{seq, e.Output})
				}
			case "fail":
				p.failed = true
				p.build = e.FailedBuild
			}
			continue
		}
		switch e.Action {
		case "run":
			p.open[e.Test] = &buffer{}
		case "output":
			// test2json names the test that printed last, so a crash after a
			// test finished is printed under its name.
			if b := p.open[e.Test]; b == nil {
				p.out.add(line{seq, e.Output})
			} else if isResult(e.Output, e.Test) {
				delete(p.open, e.Test)
			} else if !strings.HasPrefix(e.Output, "=== ") {
				b.add(line{seq, e.Output})
			}
		case "pass", "fail", "skip":
			delete(p.open, e.Test)
		}
		// A subtest's failure fails its parent too, and the issue is the parent's.
		if e.Action == "fail" && !strings.Contains(e.Test, "/") {
			p.failures = addFailure(p.failures, failure{Package: e.Package, Test: e.Test, CPU: cpu})
		}
	}

	r := report{Failures: []failure{}, Timeouts: []timeout{}, Outside: []outside{}}
	for _, name := range order {
		p := pkgs[name]
		if !p.failed {
			continue
		}
		if p.timedOut {
			t := timeout{Package: name, CPU: cpu, Seed: p.seed, Running: slices.AppendSeq([]string{}, maps.Keys(p.running))}
			slices.Sort(t.Running)
			t.Command = command(env, name, cpu, p.seed, count, race, runPattern)
			r.Timeouts = append(r.Timeouts, t)
		} else if len(p.failures) == 0 || len(p.open) > 0 && !p.testPanicked {
			// Once every test has finished, output cannot tell a crash from
			// a log, so beside failing tests only tests left open, which no
			// test's own panic explains, show a crash.
			o := outside{Package: name, CPU: cpu, Seed: p.seed, Running: slices.AppendSeq([]string{}, maps.Keys(p.open))}
			slices.Sort(o.Running)
			bufs := []*buffer{&p.out}
			if b := builds[p.build]; b != nil {
				bufs = append(bufs, b)
			}
			for _, b := range p.open {
				bufs = append(bufs, b)
			}
			o.Output, o.Omitted = excerpt(bufs)
			o.Command = command(env, name, cpu, p.seed, count, race, runPattern)
			r.Outside = append(r.Outside, o)
		}
		for _, f := range p.failures {
			f.Seed = p.seed
			f.Command = command(env, f.Package, f.CPU, f.Seed, count, race, runPattern)
			r.Failures = append(r.Failures, f)
		}
	}
	return r, nil
}

// addFailure keeps one entry per test, however many rounds failed it.
func addFailure(fs []failure, f failure) []failure {
	for _, g := range fs {
		if g.Test == f.Test {
			return fs
		}
	}
	return append(fs, f)
}

// isSummary reports whether s is one of the lines a failed package ends
// with, which say nothing the issue does not.
func isSummary(s, pkg string) bool {
	return s == "FAIL\n" || strings.HasPrefix(s, "FAIL\t"+pkg+"\t") || strings.HasPrefix(s, "FAIL\t"+pkg+" [")
}

// runningTest returns the top-level test of a line in the alarm's list of
// running tests, "\t\tTestA/sub (1m0s)".
func runningTest(s string) (string, bool) {
	s, ok := strings.CutPrefix(s, "\t\t")
	i := strings.LastIndex(s, " (")
	if !ok || i < 0 {
		return "", false
	}
	test, _, _ := strings.Cut(s[:i], "/")
	return test, true
}

// isResult reports whether s is the line that ends test, which test2json
// follows with the test's pass, fail or skip only when the next test starts.
func isResult(s, test string) bool {
	s = strings.TrimLeft(s, " ")
	for _, r := range []string{"--- PASS: ", "--- FAIL: ", "--- SKIP: "} {
		if strings.HasPrefix(s, r+test+" ") {
			return true
		}
	}
	return false
}

// excerpt merges the buffers in output order and returns the head of the
// result, within excerptLines and excerptBytes, and how many lines it leaves
// out.
func excerpt(bufs []*buffer) (string, int) {
	var all []line
	omitted := 0
	for _, b := range bufs {
		all = append(all, b.lines...)
		omitted += b.more
	}
	slices.SortFunc(all, func(a, b line) int { return a.seq - b.seq })

	var sb strings.Builder
	n := 0
	for _, l := range all {
		if n == excerptLines || sb.Len()+len(l.text) > excerptBytes {
			break
		}
		sb.WriteString(l.text)
		n++
	}
	// A first line too long for the excerpt is cut to fit.
	if n == 0 && len(all) > 0 {
		sb.WriteString(strings.ToValidUTF8(all[0].text[:excerptBytes], ""))
		n = 1
	}
	// The last line test2json gives may have no newline, and a fence after it
	// must start a line.
	if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "\n") {
		sb.WriteString("\n")
	}
	return sb.String(), omitted + len(all) - n
}

// command reproduces a failure from the repo root. The seed orders every test
// the job ran, so it runs the whole package with the job's -run pattern. A
// package that failed before its tests started printed no seed. env, when
// set, goes in front, so a test that reads it runs as it did in the job.
func command(env, pkg string, cpu int, seed string, count int, race bool, runPattern string) string {
	rel := strings.TrimPrefix(pkg, workspacePath+"/")
	var b strings.Builder
	if env != "" {
		b.WriteString(env + " ")
	}
	b.WriteString("go")
	for _, m := range outsideModules {
		if inModule, ok := strings.CutPrefix(rel, m); ok && (inModule == "" || inModule[0] == '/') {
			fmt.Fprintf(&b, " -C %s", m)
			rel = strings.TrimPrefix(inModule, "/")
			break
		}
	}
	dir := "./" + rel
	if seed == "" {
		seed = "on"
	}
	b.WriteString(" test")
	if race {
		b.WriteString(" -race")
	}
	fmt.Fprintf(&b, " -cpu %d -shuffle=%s -count=%d", cpu, seed, count)
	if runPattern != "" {
		fmt.Fprintf(&b, " -run %s", shellQuote(runPattern))
	}
	fmt.Fprintf(&b, " %s", dir)
	return b.String()
}

// checkRun checks a -run pattern as each test binary does: it splits the
// pattern at each / and | outside brackets and parentheses, rewrites each
// element as a test name is, and compiles it. Every package's binary rejects
// a pattern one rejects, and each such package would fail outside a test, an
// issue apiece. It also rejects a line break, which go test reads as _: each
// command holding the pattern is one line of the report's Markdown.
func checkRun(pattern string) error {
	if strings.ContainsAny(pattern, "\r\n") {
		return errors.New("a pattern must be one line")
	}
	var elems []string
	brackets, parens, start := 0, 0, 0
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '[':
			brackets++
		case ']':
			brackets = max(brackets-1, 0) // an unmatched ] is legal
		case '(':
			if brackets == 0 {
				parens++
			}
		case ')':
			if brackets == 0 {
				parens--
			}
		case '\\':
			i++
		case '/', '|':
			if brackets == 0 && parens == 0 {
				elems = append(elems, pattern[start:i])
				start = i + 1
			}
		}
	}
	elems = append(elems, pattern[start:])
	for _, e := range elems {
		if _, err := regexp.Compile(rewrite(e)); err != nil {
			return err
		}
	}
	return nil
}

// rewrite writes s as the testing package writes a test's name, and an
// element of -run: each space as _, each unprintable rune as its Go escape.
func rewrite(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			b.WriteByte('_')
		case !strconv.IsPrint(r):
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// shellQuote quotes s as one word for a POSIX shell: a dispatch input sets
// the pattern.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// longestBackticks returns the length of the longest run of backticks in s.
func longestBackticks(s string) int {
	longest, run := 0, 0
	for _, c := range s {
		if c == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return longest
}

// fence returns a code fence longer than any run of backticks in s, so the
// text cannot close it.
func fence(s string) string {
	return strings.Repeat("`", max(3, longestBackticks(s)+1))
}

// code returns s as a code span that no run of backticks in s can close. The
// spaces inside its delimiters, which Markdown strips, keep a backtick at
// either end of s apart from them.
func code(s string) string {
	d := strings.Repeat("`", longestBackticks(s)+1)
	return d + " " + s + " " + d
}

func markdown(r report) string {
	if len(r.Failures) == 0 && len(r.Timeouts) == 0 && len(r.Outside) == 0 {
		return "No test failed.\n"
	}
	var b strings.Builder
	if len(r.Failures) > 0 {
		b.WriteString("| Package | Test | -cpu | Seed | Reproduce |\n|---|---|---|---|---|\n")
		for _, f := range r.Failures {
			// A | in a -run pattern would end the cell, even in a code span.
			cmd := strings.ReplaceAll(code(f.Command), "|", `\|`)
			fmt.Fprintf(&b, "| %s | %s | %d | %s | %s |\n", f.Package, f.Test, f.CPU, f.Seed, cmd)
		}
	}
	for _, t := range r.Timeouts {
		fmt.Fprintf(&b, "\n%s timed out", t.Package)
		if len(t.Running) > 0 {
			fmt.Fprintf(&b, " while %s ran", strings.Join(t.Running, ", "))
		}
		fmt.Fprintf(&b, ". Reproduce with %s.\n", code(t.Command))
	}
	for _, o := range r.Outside {
		fmt.Fprintf(&b, "\n%s failed outside a test", o.Package)
		if len(o.Running) > 0 {
			fmt.Fprintf(&b, " while %s ran", strings.Join(o.Running, ", "))
		}
		fmt.Fprintf(&b, ". Reproduce with %s.\n\n", code(o.Command))
		f := fence(o.Output)
		fmt.Fprintf(&b, "%stext\n%s%s\n", f, o.Output, f)
		if o.Omitted > 0 {
			fmt.Fprintf(&b, "\n%d more lines in the job's stress.json.\n", o.Omitted)
		}
	}
	return b.String()
}
