package daemon

import "testing"

// R-669：zsh 提示符（powerlevel10k）的 gitstatusd 继承了会话的环境标记，但不是会话留下的进程，不认领；
// 真正的残留（dev server、http.server、ks hub serve）照常列出，路径里带 gitstatusd 字样的也不误伤。
func TestClassifyOrphansSkipsPromptHelper(t *testing.T) {
	gs := "/Users/x/.cache/gitstatus/gitstatusd-darwin-arm64 -G v1.5.4 -s 1 -u 1 -d 1 -c 1 -m -1 -v FATAL -t 20"
	ps := []proc{
		{pid: 10, ppid: 1, start: t2, cmd: gs},
		{pid: 11, ppid: 1, start: t2, cmd: "gitstatusd"},
		{pid: 12, ppid: 1, start: t2, cmd: "/usr/local/bin/gitstatusd-linux-x86_64 -G v1.5.4"},
		{pid: 20, ppid: 1, start: t2, cmd: "python3 -m http.server 8000"},
		{pid: 21, ppid: 1, start: t2, cmd: "node vite --port 5173"},
		{pid: 22, ppid: 1, start: t2, cmd: "/Users/x/.local/bin/ks hub serve"},
		{pid: 23, ppid: 1, start: t2, cmd: "node /p/gitstatusd-notes/server.js"},
	}
	envs := map[int]procEnv{}
	for _, p := range ps {
		envs[p.pid] = procEnv{claudePid: 999, session: "s-dead", pwd: "/p/x"}
	}
	got := map[int]bool{}
	for _, it := range classifyOrphans(ps, envs, nil, 0) {
		got[it.root.pid] = true
	}
	for _, pid := range []int{10, 11, 12} {
		if got[pid] {
			t.Fatalf("gitstatusd（pid %d）不该被认领", pid)
		}
	}
	for _, pid := range []int{20, 21, 22, 23} {
		if !got[pid] {
			t.Fatalf("普通残留 pid %d 应仍被列出：%v", pid, got)
		}
	}
}
