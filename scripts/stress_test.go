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

// Run from the repo root:
//
//	go test scripts/stress.go scripts/stress_test.go
package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const pkg = workspacePath + "/libs/go-common/logs"

// stream encodes events as go test -json writes them, one per line.
func stream(t *testing.T, events ...event) *strings.Reader {
	t.Helper()
	var b strings.Builder
	for _, e := range events {
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	return strings.NewReader(b.String())
}

func out(test, s string) event { return event{Action: "output", Package: pkg, Test: test, Output: s} }
func act(test, a string) event { return event{Action: a, Package: pkg, Test: test} }

func readStream(t *testing.T, events ...event) report {
	t.Helper()
	r, err := read(stream(t, events...), "", 4, 3, true, "")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func equal[T any](t *testing.T, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
}

func TestReadTestFailure(t *testing.T) {
	r := readStream(t,
		act("", "start"),
		out("", "-test.shuffle 42\n"),
		out("", "a log line from TestMain\n"),
		act("TestA", "run"),
		act("TestA/sub", "run"),
		act("TestA/sub", "fail"),
		act("TestA", "fail"),
		out("", "FAIL\n"),
		out("", "FAIL\t"+pkg+"\t0.1s\n"),
		act("", "fail"),
	)
	equal(t, r.Failures, []failure{{
		Package: pkg, Test: "TestA", CPU: 4, Seed: "42",
		Command: "go test -race -cpu 4 -shuffle=42 -count=3 ./libs/go-common/logs",
	}})
	equal(t, r.Outside, []outside{})
}

func TestCommandRunsAnOutsideModuleInItsDirectory(t *testing.T) {
	for _, tt := range []struct{ pkg, want string }{
		{workspacePath + "/cli/cmd", "go test -cpu 1 -shuffle=7 -count=3 ./cli/cmd"},
		{workspacePath + "/local-server/internal/agent/chat",
			"go -C local-server test -cpu 1 -shuffle=7 -count=3 ./internal/agent/chat"},
		{workspacePath + "/local-server", "go -C local-server test -cpu 1 -shuffle=7 -count=3 ./"},
		{workspacePath + "/serverx", "go test -cpu 1 -shuffle=7 -count=3 ./serverx"},
	} {
		equal(t, command("", tt.pkg, 1, "7", 3, false, ""), tt.want)
	}
}

func TestCommandSetsTheEnvironmentTheTestsRanUnder(t *testing.T) {
	got := command("SSH_AUTH_SOCK= KUBETAIL_REQUIRE_SANDBOX=1", workspacePath+"/local-server/internal/run/sandbox", 2, "7", 3, true, "")
	equal(t, got, "SSH_AUTH_SOCK= KUBETAIL_REQUIRE_SANDBOX=1 go -C local-server test -race -cpu 2 -shuffle=7 -count=3 ./internal/run/sandbox")
}

// The seed orders only the tests -run picks, so each command carries the
// job's pattern, quoted.
func TestReadCommandsCarryTheRunPattern(t *testing.T) {
	r, err := read(stream(t,
		out("", "-test.shuffle 42\n"),
		act("TestA", "run"),
		act("TestA", "fail"),
		act("", "fail"),
	), "", 4, 3, true, "^TestA$|it's")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, len(r.Failures), 1)
	equal(t, r.Failures[0].Command, `go test -race -cpu 4 -shuffle=42 -count=3 -run '^TestA$|it'\''s' ./libs/go-common/logs`)
}

func TestReadTimeoutNamesTheTestsTheAlarmLists(t *testing.T) {
	r := readStream(t,
		out("", "-test.shuffle 42\n"),
		act("TestB", "run"),
		act("TestA", "run"),
		act("TestA/sub", "run"),
		out("TestA/sub", "panic: test timed out after 90m0s\n"),
		out("TestA/sub", "\trunning tests:\n"),
		out("TestA/sub", "\t\tTestA (90m0s)\n"),
		out("TestA/sub", "\t\tTestA/sub (1m0s)\n"),
		out("TestA/sub", "\t\tTestB (90m0s)\n"),
		out("TestA/sub", "\n"),
		out("TestA/sub", "goroutine 1 [running]:\n"),
		out("TestA/sub", "\t\tTestC (1m0s)\n"),
		act("", "fail"),
	)
	equal(t, r.Timeouts, []timeout{{
		Package: pkg, CPU: 4, Seed: "42",
		Running: []string{"TestA", "TestB"},
		Command: "go test -race -cpu 4 -shuffle=42 -count=3 ./libs/go-common/logs",
	}})
	equal(t, r.Failures, []failure{})
	equal(t, r.Outside, []outside{})
}

// go test -json splits a long line into several events.
func TestReadTimeoutJoinsASplitListEntry(t *testing.T) {
	long := "TestL/" + strings.Repeat("x", 1500)
	r := readStream(t,
		out("", "-test.shuffle 42\n"),
		act("TestL", "run"),
		act(long, "run"),
		act("TestM", "run"),
		out(long, "panic: test timed out after 90m0s\n"),
		out(long, "\trunning tests:\n"),
		out(long, "\t\t"+long[:1000]),
		out(long, long[1000:]+" (90m0s)\n"),
		out(long, "\t\tTestM (90m0s)\n"),
		act("", "fail"),
	)
	equal(t, len(r.Timeouts), 1)
	equal(t, r.Timeouts[0].Running, []string{"TestL", "TestM"})
}

// A paused parallel test is not running, and the alarm leaves it out.
func TestReadTimeoutLeavesOutPausedTests(t *testing.T) {
	r := readStream(t,
		out("", "-test.shuffle 42\n"),
		act("TestA", "run"),
		act("TestA", "pause"),
		act("TestB", "run"),
		out("TestB", "panic: test timed out after 90m0s\n"),
		out("TestB", "\trunning tests:\n"),
		out("TestB", "\t\tTestB (90m0s)\n"),
		act("", "fail"),
	)
	equal(t, len(r.Timeouts), 1)
	equal(t, r.Timeouts[0].Running, []string{"TestB"})
}

// With parallel tests, the alarm can print under no test.
func TestReadTimeoutPrintedUnderNoTest(t *testing.T) {
	r := readStream(t,
		out("", "-test.shuffle 42\n"),
		act("TestA", "run"),
		act("TestA", "pause"),
		out("", "panic: test timed out after 90m0s\n"),
		act("", "fail"),
	)
	equal(t, len(r.Timeouts), 1)
	equal(t, r.Outside, []outside{})
}

// The report job's jq iterates running, which must never be null.
func TestReadTimeoutWithNoTestRunning(t *testing.T) {
	r := readStream(t,
		out("", "-test.shuffle 42\n"),
		act("TestA", "run"),
		out("TestA", "panic: test timed out after 90m0s\n"),
		act("TestA", "pass"),
		act("", "fail"),
	)
	data, err := json.Marshal(r.Timeouts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"running":[]`) {
		t.Errorf("running is not an empty array: %s", data)
	}
}

// A test that failed in one round and ran on into the round the alarm caught
// is both a failure and one of the tests the timeout names.
func TestReadTimeoutKeepsAnEarlierFailure(t *testing.T) {
	r := readStream(t,
		out("", "-test.shuffle 42\n"),
		act("TestA", "run"),
		act("TestA", "fail"),
		act("TestA", "run"),
		out("TestA", "panic: test timed out after 90m0s\n"),
		out("TestA", "\trunning tests:\n"),
		out("TestA", "\t\tTestA (90m0s)\n"),
		act("", "fail"),
	)
	equal(t, len(r.Failures), 1)
	equal(t, r.Failures[0].Test, "TestA")
	equal(t, len(r.Timeouts), 1)
	equal(t, r.Timeouts[0].Running, []string{"TestA"})
}

// go test checks -run in each package's test binary, so a bad pattern would
// fail every package outside a test.
func TestCheckRunSplitsAsGoTestDoes(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		ok      bool
	}{
		{"", true},
		{"^TestSeeded|Fuzz$", true},
		{"TestA/sub[", false},
		{"^Test[", false},
		{"Test(A|B)/x", true},
		{"Test[/|]", true},
		{`Test\/x`, true},
		{"a]/b", true},
		{"(a", false},
		{"a)|(b", false},
		// Whole, it compiles; split at the /, its second element does not.
		{`\Qa]/b\E`, false},
		// go test reads a space as _, and an invisible rune as its escape.
		{"^TestA$/^hello world$", true},
		{"^Test[ ]A$", true},
		{"^Test\u200bA$", false},
		// A line break would split the report's Markdown.
		{"^TestA$|foo\n```\nbar", false},
		{"^TestA$\r", false},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			err := checkRun(tc.pattern)
			equal(t, err == nil, tc.ok)
		})
	}
}

func TestReadCrashInRunningTest(t *testing.T) {
	r := readStream(t,
		out("", "-test.shuffle 42\n"),
		act("TestOK", "run"),
		out("TestOK", "=== RUN   TestOK\n"),
		out("TestOK", "    ok_test.go:9: noise from a test that passed\n"),
		out("TestOK", "--- PASS: TestOK (0.00s)\n"),
		act("TestOK", "pass"),
		act("TestA", "run"),
		out("TestA", "=== RUN   TestA\n"),
		act("TestA/sub", "run"),
		out("TestA/sub", "=== RUN   TestA/sub\n"),
		out("TestA/sub", "Exception 0xc0000005 0x8 0x0 0x0\n"),
		out("TestA/sub", "PC=0x0\n"),
		out("", "FAIL\t"+pkg+"\t0.2s\n"),
		act("", "fail"),
	)
	equal(t, r.Failures, []failure{})
	equal(t, r.Outside, []outside{{
		Package: pkg, CPU: 4, Seed: "42",
		Running: []string{"TestA", "TestA/sub"},
		Output:  "Exception 0xc0000005 0x8 0x0 0x0\nPC=0x0\n",
		Command: "go test -race -cpu 4 -shuffle=42 -count=3 ./libs/go-common/logs",
	}})
}

// test2json sends a test's pass only when the next test starts, so a crash
// right after a test ends is printed under that test's name.
func TestReadCrashAfterTestEnded(t *testing.T) {
	r := readStream(t,
		out("", "-test.shuffle 42\n"),
		act("TestA", "run"),
		act("TestA/sub", "run"),
		out("TestA/sub", "    --- PASS: TestA/sub (0.00s)\n"),
		out("TestA/sub", "fatal error: unknown caller pc\n"),
		act("TestA/sub", "pass"),
		act("", "fail"),
	)
	equal(t, len(r.Outside), 1)
	equal(t, r.Outside[0].Running, []string{"TestA"})
	equal(t, r.Outside[0].Output, "fatal error: unknown caller pc\n")
}

// A crash is reported even when an earlier test failed.
func TestReadCrashAfterAnotherTestFailed(t *testing.T) {
	r := readStream(t,
		out("", "-test.shuffle 42\n"),
		act("TestA", "run"),
		out("TestA", "=== RUN   TestA\n"),
		out("TestA", "    a_test.go:9: boom\n"),
		out("TestA", "--- FAIL: TestA (0.00s)\n"),
		act("TestA", "fail"),
		act("TestB", "run"),
		out("TestB", "=== RUN   TestB\n"),
		out("TestB", "fatal error: unknown caller pc\n"),
		out("", "FAIL\n"),
		out("", "FAIL\t"+pkg+"\t0.2s\n"),
		act("", "fail"),
	)
	command := "go test -race -cpu 4 -shuffle=42 -count=3 ./libs/go-common/logs"
	equal(t, r.Failures, []failure{{Package: pkg, Test: "TestA", CPU: 4, Seed: "42", Command: command}})
	equal(t, r.Outside, []outside{{
		Package: pkg, CPU: 4, Seed: "42",
		Running: []string{"TestB"},
		Output:  "fatal error: unknown caller pc\n",
		Command: command,
	}})
}

// A test that panics prints its --- FAIL line first, and its panic ends the
// test binary with other tests still open: that is the test's failure alone.
func TestReadTestPanic(t *testing.T) {
	r := readStream(t,
		out("", "-test.shuffle 42\n"),
		act("TestA", "run"),
		act("TestA", "pause"),
		act("TestB", "run"),
		act("TestB", "pause"),
		act("TestA", "cont"),
		act("TestB", "cont"),
		act("TestA/sub", "run"),
		out("TestA/sub", "--- FAIL: TestA/sub (0.00s)\n"),
		act("TestA/sub", "fail"),
		out("TestA", "--- FAIL: TestA (0.05s)\n"),
		out("TestA", "panic: oops [recovered, repanicked]\n"),
		out("TestA", "\n"),
		out("TestA", "goroutine 7 [running]:\n"),
		out("TestA", "testing.tRunner.func1.2({0x37a1c8, 0x1fedb8})\n"),
		act("TestA", "fail"),
		out("", "FAIL\t"+pkg+"\t0.1s\n"),
		act("", "fail"),
	)
	equal(t, len(r.Failures), 1)
	equal(t, r.Failures[0].Test, "TestA")
	equal(t, r.Outside, []outside{})
}

// test2json prints a panic under the test that printed last. Its stack,
// not that name, says whose it is.
func TestReadPanicOwnerFromItsStack(t *testing.T) {
	t.Run("a goroutine of an open test, under a failed test", func(t *testing.T) {
		r := readStream(t,
			out("", "-test.shuffle 42\n"),
			act("TestB", "run"),
			act("TestA", "run"),
			out("TestA", "--- FAIL: TestA (0.00s)\n"),
			out("TestA", "panic: worker\n"),
			out("TestA", "\n"),
			out("TestA", "goroutine 9 [running]:\n"),
			out("TestA", "scratch.TestB.func1()\n"),
			out("TestA", "created by scratch.TestB in goroutine 7\n"),
			out("TestA", "\n"),
			out("TestA", "goroutine 1 [chan receive]:\n"),
			out("TestA", "testing.tRunner.func1()\n"),
			act("TestA", "fail"),
			act("", "fail"),
		)
		equal(t, len(r.Failures), 1)
		equal(t, len(r.Outside), 1)
		equal(t, r.Outside[0].Running, []string{"TestB"})
	})
	t.Run("a failed test's, under an open test", func(t *testing.T) {
		r := readStream(t,
			out("", "-test.shuffle 42\n"),
			act("TestA", "run"),
			act("TestB", "run"),
			out("TestA", "--- FAIL: TestA (0.00s)\n"),
			act("TestA", "fail"),
			// TestB printed with no newline.
			out("TestB", "progress...panic: oops [recovered, repanicked]\n"),
			out("TestB", "goroutine 8 [running]:\n"),
			out("TestB", "testing.tRunner.func1.2({0x37a1c8, 0x1fedb8})\n"),
			out("TestB", "scratch.TestA(0xc0000d0488)\n"),
			act("", "fail"),
		)
		equal(t, len(r.Failures), 1)
		equal(t, r.Outside, []outside{})
	})
}

// Once every test has finished, a diagnostic printed under a finished test's
// name is not a crash: a running test's race, which fails that test, or a
// recovered panic logged.
func TestReadDiagnosticUnderAFinishedTest(t *testing.T) {
	for name, report := range map[string][]string{
		"race":  {"WARNING: DATA RACE\n", "  scratch.TestA.func2()\n"},
		"panic": {"panic: bad input\n"},
	} {
		t.Run(name, func(t *testing.T) {
			events := []event{
				out("", "-test.shuffle 42\n"),
				act("TestA", "run"),
				act("TestDone", "run"),
				out("TestDone", "--- PASS: TestDone (0.00s)\n"),
			}
			for _, s := range report {
				events = append(events, out("TestDone", s))
			}
			events = append(events,
				act("TestDone", "pass"),
				out("TestA", "--- FAIL: TestA (0.04s)\n"),
				act("TestA", "fail"),
				out("", "FAIL\n"),
				act("", "fail"),
			)
			r := readStream(t, events...)
			equal(t, len(r.Failures), 1)
			equal(t, r.Outside, []outside{})
		})
	}
}

func TestReadPanicInTestMain(t *testing.T) {
	r := readStream(t,
		act("", "start"),
		out("", "panic: boom\n"),
		out("", "\n"),
		out("", "goroutine 1 [running]:\n"),
		out("", "FAIL\t"+pkg+"\t0.004s\n"),
		act("", "fail"),
	)
	equal(t, r.Outside, []outside{{
		Package: pkg, CPU: 4,
		Running: []string{},
		Output:  "panic: boom\n\ngoroutine 1 [running]:\n",
		Command: "go test -race -cpu 4 -shuffle=on -count=3 ./libs/go-common/logs",
	}})
}

func TestReadBuildFailure(t *testing.T) {
	build := pkg + " [" + pkg + ".test]"
	r := readStream(t,
		event{Action: "build-output", ImportPath: build, Output: "# " + build + "\n"},
		event{Action: "build-output", ImportPath: build, Output: "./a.go:2:12: undefined: x\n"},
		event{Action: "build-fail", ImportPath: build},
		event{Action: "build-output", ImportPath: "other [other.test]", Output: "not this one\n"},
		act("", "start"),
		out("", "FAIL\t"+pkg+" [build failed]\n"),
		event{Action: "fail", Package: pkg, FailedBuild: build},
	)
	equal(t, len(r.Outside), 1)
	equal(t, r.Outside[0].Output, "# "+build+"\n./a.go:2:12: undefined: x\n")
}

func TestReadPassingPackage(t *testing.T) {
	r := readStream(t,
		act("TestA", "run"),
		out("TestA", "some output\n"),
		act("TestA", "pass"),
		act("", "pass"),
	)
	equal(t, r, report{Failures: []failure{}, Timeouts: []timeout{}, Outside: []outside{}})
}

func TestExcerpt(t *testing.T) {
	lines := func(n int, text string) *buffer {
		b := &buffer{}
		for i := range n {
			b.add(line{i, text})
		}
		return b
	}

	t.Run("bounds the lines", func(t *testing.T) {
		got, omitted := excerpt([]*buffer{lines(excerptLines+10, "x\n")})
		equal(t, got, strings.Repeat("x\n", excerptLines))
		equal(t, omitted, 10)
	})

	t.Run("bounds the bytes", func(t *testing.T) {
		long := strings.Repeat("y", 999) + "\n"
		got, omitted := excerpt([]*buffer{lines(10, long)})
		equal(t, got, strings.Repeat(long, excerptBytes/len(long)))
		equal(t, omitted, 10-excerptBytes/len(long))
	})

	t.Run("cuts a first line too long", func(t *testing.T) {
		got, omitted := excerpt([]*buffer{lines(2, strings.Repeat("z", 2*excerptBytes))})
		equal(t, got, strings.Repeat("z", excerptBytes)+"\n")
		equal(t, omitted, 1)
	})

	t.Run("merges buffers in output order", func(t *testing.T) {
		a := &buffer{lines: []line{{1, "a1\n"}, {3, "a3\n"}}}
		b := &buffer{lines: []line{{2, "b2\n"}}, more: 4}
		got, omitted := excerpt([]*buffer{a, b})
		equal(t, got, "a1\nb2\na3\n")
		equal(t, omitted, 4)
	})

	t.Run("ends with a newline", func(t *testing.T) {
		got, _ := excerpt([]*buffer{{lines: []line{{1, "no newline"}}}})
		equal(t, got, "no newline\n")
	})
}

func TestFence(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", "```"},
		{"a ` b `` c", "```"},
		{"```", "````"},
		{"a ````` b", "``````"},
	} {
		t.Run(fmt.Sprintf("%q", tc.in), func(t *testing.T) {
			equal(t, fence(tc.in), tc.want)
		})
	}
}

func TestMarkdownFencesOutput(t *testing.T) {
	md := markdown(report{Failures: []failure{}, Outside: []outside{{
		Package: pkg, Running: []string{"TestA"}, Output: "```\nescape\n", Omitted: 2, Command: "go test",
	}}})
	for _, want := range []string{
		pkg + " failed outside a test while TestA ran.",
		"````text\n```\nescape\n````\n",
		"2 more lines",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
}

// A -run alternation puts a | in the command, which would split its table cell.
func TestMarkdownEscapesPipesInTheTable(t *testing.T) {
	md := markdown(report{Failures: []failure{{
		Package: pkg, Test: "TestA", CPU: 4, Seed: "42", Command: "go test -run '^TestA|B$' ./x",
	}}})
	want := "| ` go test -run '^TestA\\|B$' ./x ` |\n"
	if !strings.Contains(md, want) {
		t.Errorf("markdown lacks %q:\n%s", want, md)
	}
}

func TestCode(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"go test", "` go test `"},
		{"-run '^A|`'", "`` -run '^A|`' ``"},
		{"a `` b", "``` a `` b ```"},
	} {
		t.Run(tc.in, func(t *testing.T) {
			equal(t, code(tc.in), tc.want)
		})
	}
}

func TestMarkdownNamesATimeout(t *testing.T) {
	md := markdown(report{Timeouts: []timeout{{
		Package: pkg, Running: []string{"TestA", "TestB"}, Command: "go test",
	}}})
	want := pkg + " timed out while TestA, TestB ran. Reproduce with ` go test `.\n"
	if !strings.Contains(md, want) {
		t.Errorf("markdown lacks %q:\n%s", want, md)
	}
}
