// Command faketool is a tool of the tool contract for the tests of the
// conformance harness. The link flag -X main.bug=<rule> makes it break one
// rule of the contract, so each check of the harness has a tool that fails
// it.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/safedep/dry/toolcontract"
)

var (
	// bug names the rule that the tool breaks. Empty is a good tool.
	bug string
	// systemDir is the folder of the files of setup install --system.
	systemDir string
)

const name = "faketool"

func main() {
	args := strings.Join(os.Args[1:], " ")
	switch args {
	case "version -o json":
		version()
	case "sleep":
		time.Sleep(15 * time.Second)
	case "sleep-pid":
		pid := []byte(strconv.Itoa(os.Getpid()))
		if err := os.WriteFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "child.pid"), pid, 0o600); err != nil {
			panic(err)
		}
		time.Sleep(15 * time.Second)
	case "status -o json":
		status()
	case "setup install -o json":
		install(userFile(), toolcontract.ScopeUser)
	case "setup remove -o json":
		remove(userFile())
	case "setup install --system -o json":
		if bug == "system-path-helper" {
			_ = exec.Command("id").Run()
		}
		install(filepath.Join(systemDir, "faketool.conf"), toolcontract.ScopeSystem)
	case "setup remove --system -o json":
		remove(filepath.Join(systemDir, "faketool.conf"))
	default:
		fmt.Fprintf(os.Stderr, "faketool: unknown command %q\n", args)
		os.Exit(toolcontract.ExitInvalidInput)
	}
}

func print(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(data))
}

func version() {
	v := toolcontract.Version{Tool: name, Version: "1.0.0", OS: runtime.GOOS, Arch: runtime.GOARCH,
		Contract: "safedep.tool/1", UseCases: []string{toolcontract.UseCasePackages}}
	switch bug {
	case "version-name":
		v.Tool = "othertool"
	case "version-legacy":
		v.Contract = ""
	case "version-exits-child-holds-stdout":
		startChildThatHoldsStdout()
	case "version-fails-child-holds-stdout":
		startChildThatHoldsStdout()
		os.Exit(1)
	case "version-floods-exits-child-holds-stdout":
		startChildThatHoldsStdout()
		_, _ = os.Stdout.Write(bytes.Repeat([]byte(" "), 5<<20))
	case "version-child-holds-stdout":
		child := exec.Command(os.Args[0], "sleep")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			panic(err)
		}
		time.Sleep(time.Hour)
	}
	print(v)
}

// startChildThatHoldsStdout starts a child that inherits stdout and sleeps,
// and waits until the child writes its pid to child.pid in XDG_STATE_HOME.
func startChildThatHoldsStdout() {
	child := exec.Command(os.Args[0], "sleep-pid")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		panic(err)
	}
	for i := 0; i < 50; i++ {
		if _, err := os.Stat(filepath.Join(os.Getenv("XDG_STATE_HOME"), "child.pid")); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func status() {
	rep := toolcontract.Report{Schema: toolcontract.ReportSchema, Tool: name, State: toolcontract.StateOK, Issues: []toolcontract.Issue{}}
	state := filepath.Join(os.Getenv("XDG_STATE_HOME"), name)
	if err := os.MkdirAll(state, 0o700); err == nil {
		_ = os.WriteFile(filepath.Join(state, "last-status"), []byte("ok\n"), 0o600)
	}
	if rel, ok := strings.CutPrefix(bug, "status-writes-under:"); ok {
		dir := filepath.Join(os.Getenv("HOME"), filepath.FromSlash(rel), name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			panic(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "last-status"), []byte("ok\n"), 0o600); err != nil {
			panic(err)
		}
	}
	switch bug {
	case "status-two-documents":
		print(rep)
	case "status-no-state":
		rep.State, rep.Result, rep.Changed = "", toolcontract.ResultOK, new(bool)
	case "status-writes-home":
		_ = os.WriteFile(filepath.Join(os.Getenv("HOME"), ".faketool-status"), []byte("ok\n"), 0o600)
	case "status-creates-folder":
		_ = os.Mkdir(filepath.Join(os.Getenv("HOME"), ".faketool"), 0o700)
	case "status-floods-stdout":
		_, _ = os.Stdout.Write(bytes.Repeat([]byte(" "), 5<<20))
	case "status-floods-stderr":
		_, _ = os.Stderr.Write(bytes.Repeat([]byte("x"), 2<<20))
	case "status-exit-code":
		rep.State = toolcontract.StateDegraded
		print(rep)
		return
	}
	print(rep)
	os.Exit(rep.State.ExitCode())
}

func userFile() string {
	return filepath.Join(os.Getenv("HOME"), ".faketool", "hook")
}

func install(path string, scope toolcontract.Scope) {
	switch bug {
	case "setup-invalid-input":
		refuse(toolcontract.ResultInvalidInput)
	case "setup-failed":
		refuse(toolcontract.ResultFailed)
	case "setup-not-supported":
		refuse(toolcontract.ResultNotSupported)
	}
	want := []byte("hook of faketool\n")
	changed := false
	old, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(old, want) || bug == "setup-rewrites" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			fail(err)
		}
		if err := os.WriteFile(path, want, 0o644); err != nil {
			fail(err)
		}
		changed = true
	}
	if bug == "setup-rewrites" {
		changed = false
	}
	rep := toolcontract.Report{Schema: toolcontract.ReportSchema, Tool: name, Result: toolcontract.ResultOK, Changed: &changed,
		Issues: []toolcontract.Issue{}, Wrote: []toolcontract.Wrote{{Kind: toolcontract.WroteFile, Path: path, Scope: scope}}}
	switch bug {
	case "setup-exit-code":
		rep.Result = toolcontract.ResultPartial
	case "setup-second-wrote-differs":
		if !changed {
			rep.Wrote = nil
		}
	case "setup-wrote-missing":
		rep.Wrote = append(rep.Wrote, toolcontract.Wrote{Kind: toolcontract.WroteFile, Path: path + ".missing", Scope: scope})
	}
	print(rep)
}

func remove(path string) {
	changed := false
	if bug != "remove-leaves-file" {
		err := os.Remove(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			fail(err)
		}
		changed = err == nil
	}
	print(toolcontract.Report{Schema: toolcontract.ReportSchema, Tool: name, Result: toolcontract.ResultOK, Changed: &changed, Issues: []toolcontract.Issue{}})
}

// refuse prints a report with the result res that changed nothing, and
// exits by that result.
func refuse(res toolcontract.Result) {
	print(toolcontract.Report{Schema: toolcontract.ReportSchema, Tool: name, Result: res, Changed: new(bool), Issues: []toolcontract.Issue{}})
	os.Exit(res.ExitCode())
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	print(toolcontract.Report{Schema: toolcontract.ReportSchema, Tool: name, Result: toolcontract.ResultFailed, Changed: new(bool), Issues: []toolcontract.Issue{}})
	os.Exit(toolcontract.ExitFailed)
}
