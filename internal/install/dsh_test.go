package install

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestDSHPatchAddAndRemove(t *testing.T) {
	// 1. 新 profile 的空数组 []
	next, changed := dshPatchAdd("# comment\n[]\n")
	if !changed || !dshPatchHasPlugin(next) || strings.Contains(next, "[]") {
		t.Fatalf("add to empty array failed: changed=%v\n%s", changed, next)
	}
	// 幂等
	if _, again := dshPatchAdd(next); again {
		t.Fatal("second dshPatchAdd should be no-op")
	}
	// 移除后恢复合法空数组 [] 并保留注释
	back, removed := dshPatchRemove(next)
	if !removed || dshPatchHasPlugin(back) || !strings.Contains(back, "[]") || !strings.Contains(back, "# comment") {
		t.Fatalf("remove to empty failed: removed=%v\n%s", removed, back)
	}

	// 2. 已有桌面版配置（不破坏原有 ui-chat / ui-cua 项，末尾无换行也能补齐）
	desktopPatch := "# patch\n- id: ui-chat\n  name: \"@deepseek-ai/dsh-client-ui-chat\"\n  config:\n    transcriptView: standard\n- id: ui-cua\n  name: \"@deepseek-ai/dsh-cua\"\n  config:\n    blockSystemInput: false"
	added, changed := dshPatchAdd(desktopPatch)
	if !changed || !dshPatchHasPlugin(added) || !strings.Contains(added, "ui-chat") || !strings.Contains(added, "ui-cua") {
		t.Fatalf("add to desktop patch failed:\n%s", added)
	}
	restored, removed := dshPatchRemove(added)
	if !removed || dshPatchHasPlugin(restored) || !strings.Contains(restored, "ui-chat") || !strings.Contains(restored, "blockSystemInput: false") {
		t.Fatalf("remove from desktop patch lost sibling entries:\n%s", restored)
	}
}

func TestDSHInstallStatusProbeAndUninstall(t *testing.T) {
	home := t.TempDir()
	ksHome := filepath.Join(home, ".kitestring")
	dshHome := filepath.Join(home, ".dsh")
	t.Setenv("KS_HOME", ksHome)
	t.Setenv("DSH_HOME", dshHome)

	// 准备 desktop 与 web 两个已初始化 profile 及 runtime.json
	for _, p := range []string{"desktop", "web"} {
		pDir := filepath.Join(dshHome, "profiles", p)
		if err := os.MkdirAll(pDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pDir, "cordis.patch.yml"), []byte("[]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pDir, "package.json"), []byte(`{"name":"dsh-profile-`+p+`","dependencies":{}}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rtDir := filepath.Join(dshHome, "dsh-runtimes", "dsh-primary-runtime")
	if err := os.MkdirAll(rtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rtDir, "runtime.json"), []byte(`{"desktopVersion":"0.3.0-rc.4"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var calls [][]string
	oldCLI, oldRun := dshCLIHook, dshRunHook
	dshCLIHook = func(string, string) string { return "/fake/dsh" }
	dshRunHook = func(bin string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{bin}, args...))
		// 模拟 dsh plugin add / remove 更新 package.json dependencies
		if len(args) >= 5 && args[0] == "plugin" && args[1] == "--profile" {
			prof := args[2]
			pkgPath := dshProfilePkgPath(home, prof)
			b, _ := os.ReadFile(pkgPath)
			var pkg map[string]any
			_ = json.Unmarshal(b, &pkg)
			deps, _ := pkg["dependencies"].(map[string]any)
			if deps == nil {
				deps = map[string]any{}
			}
			if args[3] == "add" {
				deps[dshPluginPkgName] = args[4]
			} else if args[3] == "remove" {
				delete(deps, dshPluginPkgName)
			}
			pkg["dependencies"] = deps
			out, _ := json.MarshalIndent(pkg, "", "  ")
			_ = os.WriteFile(pkgPath, out, 0o644)
		}
		return []byte("ok"), nil
	}
	defer func() {
		dshCLIHook = oldCLI
		dshRunHook = oldRun
	}()

	// 安装前探测：已安装 0.3.0-rc.4，有 desktop/web，尚未接入
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	before := probeDSHAt(home, "windows", now)
	if before.Tool != protocol.ToolDSH || !before.Installed || before.Version != "0.3.0-rc.4" {
		t.Fatalf("unexpected before probe: %+v", before)
	}
	if !slices.Equal(before.DSHProfiles, []string{"desktop", "web"}) || len(before.DSHConnectedProfiles) != 0 {
		t.Fatalf("unexpected before profiles: %+v", before)
	}

	// 执行安装（仅 desktop）
	var buf bytes.Buffer
	err := dshInstall(Options{DSH: true, DSHExplicit: true, DSHProfiles: []string{"desktop"}, Out: &buf}, home, false)
	if err != nil {
		t.Fatalf("dshInstall failed: %v\n%s", err, buf.String())
	}
	for _, rel := range []string{"package.json", "index.js", "lib/daemon.js", "lib/mcp.js", "lib/schema.js"} {
		if _, err := os.Stat(filepath.Join(ksHome, "dsh-plugin", filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing extracted plugin file %s: %v", rel, err)
		}
	}
	if len(calls) != 1 || calls[0][3] != "desktop" || calls[0][4] != "add" || !strings.HasPrefix(calls[0][5], "link:") {
		t.Fatalf("unexpected dsh CLI calls: %+v", calls)
	}

	// 安装后探测：desktop 已接入，web 未接入
	after := probeDSHAt(home, "windows", now)
	if !slices.Equal(after.DSHConnectedProfiles, []string{"desktop"}) {
		t.Fatalf("expected desktop connected, got %+v", after)
	}

	// ks install --status 包含 DSH 区块
	var stBuf bytes.Buffer
	if err := status(Options{KS: "/fake/ks", Out: &stBuf}, home); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stBuf.String(), "[DeepSeek Harness（0.3.0-rc.4") || !strings.Contains(stBuf.String(), "✓ 配置 desktop") {
		t.Fatalf("status missing DSH details:\n%s", stBuf.String())
	}

	// 再次 SyncDSHPlugin 应为幂等（updated=false）
	if _, updated, err := SyncDSHPlugin(home, false, nil); err != nil || updated {
		t.Fatalf("second SyncDSHPlugin should be unchanged: updated=%v err=%v", updated, err)
	}

	// 卸载全部（不指定 profile）：移除 patch、调用 remove 并清理托管副本
	buf.Reset()
	if err := dshInstall(Options{DSH: true, DSHExplicit: true, Out: &buf}, home, true); err != nil {
		t.Fatalf("dsh uninstall failed: %v\n%s", err, buf.String())
	}
	afterUninstall := probeDSHAt(home, "windows", now)
	if len(afterUninstall.DSHConnectedProfiles) != 0 {
		t.Fatalf("expected no connected profiles after uninstall, got %+v", afterUninstall)
	}
	if _, err := os.Stat(filepath.Join(ksHome, "dsh-plugin")); !os.IsNotExist(err) {
		t.Fatalf("expected managed dsh-plugin dir removed, err=%v", err)
	}
}

func TestDSHImplicitSkipWhenAbsent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KS_HOME", filepath.Join(home, ".kitestring"))
	t.Setenv("DSH_HOME", filepath.Join(home, ".dsh"))
	oldCLI := dshCLIHook
	dshCLIHook = func(string, string) string { return "" }
	defer func() { dshCLIHook = oldCLI }()

	var buf bytes.Buffer
	if err := dshInstall(Options{DSH: true, DSHExplicit: false, Out: &buf}, home, false); err != nil {
		t.Fatalf("implicit dsh install should skip cleanly when absent, got: %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("implicit skip should not print DSH header, got: %q", buf.String())
	}
	// 显式指定 dsh 时必须给出清晰报错
	if err := dshInstall(Options{DSH: true, DSHExplicit: true, Out: &buf}, home, false); err == nil {
		t.Fatal("explicit dsh install must error when DSH is absent")
	}
}
