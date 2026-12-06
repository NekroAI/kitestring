package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// handleProbeDirs 只读检查已知路径是否存在，并在常用代码目录（深度 ≤2 层）按 git remote 寻找候选项目目录（R-627）。
// 绝不修改磁盘或执行 git clone。
func (d *Daemon) handleProbeDirs(q protocol.ProbeDirsReq) protocol.ProbeDirsResult {
	d.mu.Lock()
	fn := d.probeDirsFn
	d.mu.Unlock()
	if fn != nil {
		res := fn(q)
		res.ReqID = q.ReqID
		return res
	}
	return probeLocalDirs(q)
}

func probeLocalDirs(q protocol.ProbeDirsReq) protocol.ProbeDirsResult {
	res := protocol.ProbeDirsResult{ReqID: q.ReqID}
	seenExisting := map[string]bool{}
	for _, p := range q.CheckPaths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			norm := devicePath(p)
			if !seenExisting[norm] {
				seenExisting[norm] = true
				res.ExistingPaths = append(res.ExistingPaths, norm)
			}
		}
	}

	wantRemote := normalizeRemoteLocal(q.ProjectRemote)
	wantName := strings.ToLower(strings.TrimSpace(q.ProjectName))
	if wantRemote == "" && wantName == "" {
		return res
	}

	roots := buildCodeSearchRoots(q.KnownRoots)
	seenCand := map[string]bool{}
	for _, root := range roots {
		scanRootForRepo(root, 0, 2, wantRemote, wantName, seenCand, &res.Candidates)
	}
	return res
}

func buildCodeSearchRoots(knownRoots []string) []string {
	var raw []string
	raw = append(raw, knownRoots...)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, sub := range []string{"Projects", "projects", "Code", "code", "src", "workspace", "workspaces", "dev", "Developer", "repos"} {
			raw = append(raw, filepath.Join(home, sub))
		}
	}
	if runtime.GOOS == "windows" {
		for _, drv := range []string{"C:", "D:", "E:", "F:"} {
			for _, sub := range []string{"Projects", "Code", "workspace", "src", "repos"} {
				raw = append(raw, filepath.Join(drv+`\`, sub))
			}
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, r := range raw {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		clean := devicePath(filepath.Clean(r))
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		if st, err := os.Stat(clean); err == nil && st.IsDir() {
			seen[key] = true
			out = append(out, clean)
		}
	}
	return out
}

func scanRootForRepo(dir string, depth, maxDepth int, wantRemote, wantName string, seen map[string]bool, out *[]protocol.ProbeDirCandidate) {
	if len(*out) >= 12 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "dist" || name == "build" || name == "target" {
			continue
		}
		sub := filepath.Join(dir, name)
		if protocol.IsTempWorktreePath(sub) {
			continue
		}
		gitEntry := filepath.Join(sub, ".git")
		if st, serr := os.Stat(gitEntry); serr == nil {
			isWT := !st.IsDir()
			if matched, rem := matchDirRepo(sub, wantRemote, wantName); matched {
				norm := devicePath(sub)
				key := strings.ToLower(norm)
				if !seen[key] {
					seen[key] = true
					*out = append(*out, protocol.ProbeDirCandidate{
						Path:     norm,
						Remote:   rem,
						Worktree: isWT,
					})
				}
			}
			// 已经是 git 仓库就不再往子目录深扫
			continue
		}
		if depth+1 < maxDepth {
			scanRootForRepo(sub, depth+1, maxDepth, wantRemote, wantName, seen, out)
		}
	}
}

func matchDirRepo(dir, wantRemote, wantName string) (bool, string) {
	info := readGitBasics(dir)
	if !info.Available {
		return false, ""
	}
	normRem := normalizeRemoteLocal(info.Remote)
	if wantRemote != "" {
		return normRem != "" && normRem == wantRemote, normRem
	}
	return wantName != "" && strings.EqualFold(filepath.Base(dir), wantName), normRem
}

// normalizeRemoteLocal 与 store.NormalizeRemote 保持一致（daemon 包不依赖 store）。
func normalizeRemoteLocal(remote string) string {
	r := strings.TrimSpace(remote)
	if r == "" {
		return ""
	}
	r = strings.TrimSuffix(r, "/")
	r = strings.TrimSuffix(r, ".git")
	for _, p := range []string{"https://", "http://", "ssh://", "git://"} {
		r = strings.TrimPrefix(r, p)
	}
	if i := strings.Index(r, "@"); i >= 0 && i < strings.IndexAny(r+":/", ":/") {
		r = r[i+1:]
	}
	if i := strings.Index(r, ":"); i >= 0 && !strings.Contains(r[:i], "/") {
		rest := r[i+1:]
		if j := strings.Index(rest, "/"); j > 0 && allDigitsLocal(rest[:j]) {
			rest = rest[j+1:]
		}
		r = r[:i] + "/" + rest
	}
	return strings.ToLower(r)
}

func allDigitsLocal(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
