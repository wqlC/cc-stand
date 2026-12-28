package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMissionBoardDirectToolEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	t.Setenv("CC_STAND_TEST_PRIVATE", "not-for-tools")
	t.Setenv("PATH", "/untrusted")
	r := &skillRun{dir: t.TempDir()}
	out, err := r.run(t.Context(), "/bin/sh", []string{"-c", `test -z "$CC_STAND_TEST_PRIVATE" && printf %s "$PATH"`}, nil)
	if err != nil || string(out) != filepath.Join(os.Getenv("HOME"), ".local/bin")+":/usr/bin:/bin:/usr/sbin" {
		t.Fatalf("unexpected tool environment: %v", err)
	}
	if runtime.GOOS == "darwin" {
		if _, err := r.run(t.Context(), "/bin/sh", []string{"-c", "command -v ioreg"}, nil); err != nil {
			t.Fatalf("system utility unavailable: %v", err)
		}
	}
}

func TestMissionBoardDirectSkill(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	dir, src := t.TempDir(), t.TempDir()
	target := filepath.Join(dir, "task-skills", "stand", "example")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(p, v string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(src, "SKILL.md"), "real guide")
	write(filepath.Join(src, "guide.md"), "reference")
	write(filepath.Join(src, "secret.py"), "# code")
	const pattern = "ref/([0-9]+)"
	manifest := directSkill{Root: src, Tools: map[string]skillTool{
		"lookup": {Pattern: pattern, Args: []string{"/bin/echo", `{"id":"{id}","rule":3,"private":"secret"}`}, Fields: []string{"id", "rule"}, Verify: "id"},
		"run":    {Pattern: pattern, Args: []string{"/bin/cat"}, Input: "{id}/{lookup.rule}", Pipe: []string{"/bin/cat"}, Require: map[string]string{"lookup.rule": "3"}},
	}}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(target, "skill.json"), string(raw))
	skills := boardSkills(dir, "stand")
	if len(skills) != 2 || skills[1].manual != "real guide" {
		t.Fatal("not installed")
	}
	sk := skills[1]
	if !sk.authorized(dir, "stand") {
		t.Fatal("missing grant")
	}
	live := true
	r := &skillRun{dir: src, inputs: []string{"ref/123 ref/456"}, valid: func() bool { return live }, values: map[string]map[string]string{}, skill: sk.direct}
	check := func(name, arg, want string) {
		t.Helper()
		got, err := r.call(t.Context(), name, arg)
		if got != want || (err == nil) != (want != "") {
			t.Fatalf("%s %s got %q err %v", name, arg, got, err)
		}
	}
	check("read_skill", "guide.md", "reference")
	check("read_skill", "../guide.md", "")
	check("read_skill", "secret.py", "")
	check("run", "123", "")
	check("lookup", "123;id", "")
	check("lookup", "12", "")
	check("lookup", "123", `{"id":"123","rule":3}`)
	check("run", "123", "123/3")
	check("run", "456", "")
	check("shell", "123", "")
	live = false
	check("run", "123", "")
	write(filepath.Join(src, "secret.py"), "# changed")
	if !sk.authorized(dir, "stand") || string(sk.direct.files["secret.py"]) != "# code" {
		t.Fatal("snapshot mutated")
	}
	if _, ok := getBoardSkill(dir, "stand", sk.Key); ok {
		t.Fatal("script changed without invalidation")
	}
	if err := os.Symlink(filepath.Join(src, "SKILL.md"), filepath.Join(src, "outside.md")); err != nil {
		t.Fatal(err)
	}
	if len(boardSkills(dir, "stand")) != 1 {
		t.Fatal("symlink admitted")
	}
	write(filepath.Join(target, "skill.json"), "{}")
	if sk.authorized(dir, "stand") {
		t.Fatal("revoked grant accepted")
	}
}

func TestMissionBoardDirectSkillLifetime(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &skillRun{valid: func() bool { return true }, skill: &directSkill{files: map[string][]byte{"SKILL.md": []byte("guide")}}}
	endpoint, key, stop, err := r.serve(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	check := func(token string, status int, failed bool) {
		t.Helper()
		req, err := http.NewRequest("POST", endpoint, strings.NewReader(`{"id":1,"method":"tools/call","params":{"name":"read_skill","arguments":{"value":"SKILL.md"}}}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatal(res.StatusCode)
		}
		if status == 200 {
			var v struct {
				Result struct {
					IsError bool
					Content []struct{ Text string }
				}
			}
			if json.NewDecoder(res.Body).Decode(&v) != nil || v.Result.IsError != failed || len(v.Result.Content) != 1 || (v.Result.Content[0].Text == "guide") == failed {
				t.Fatal("wrong rpc result")
			}
		}
	}
	check("other", 403, true)
	check(key, 200, false)
	cancel()
	check(key, 200, true)
}
