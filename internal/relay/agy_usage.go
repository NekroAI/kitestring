package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// ErrAgyUsageUnavailable 表示本机没有 agy、或 agy 版本没有 usage 子命令（低于 1.5.22），不算错误、不上报。
var ErrAgyUsageUnavailable = errors.New("本机 agy 不支持读取额度")

// FetchAgyQuota 运行 agy usage --json 读取 Antigravity 账号剩余额度（R-626）。
func (d *AgyDriver) FetchAgyQuota(ctx context.Context) (*protocol.AgyQuota, error) {
	bin, err := d.resolveAgyBin()
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrAgyUsageUnavailable, err)
	}
	ver, err := d.AgyVersion(ctx, bin)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrAgyUsageUnavailable, err)
	}
	if !AgyVersionAtLeast(ver, AgyUsageMinVersion) {
		return nil, fmt.Errorf("%w：agy %s 低于 %s", ErrAgyUsageUnavailable, ver, AgyUsageMinVersion)
	}
	out, err := d.runAgy(ctx, bin, "usage", "--json")
	if err != nil {
		return nil, fmt.Errorf("agy usage 失败：%v", err)
	}
	q, err := ParseAgyUsageJSON(out, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if home, herr := os.UserHomeDir(); herr == nil {
		q.DefaultModel = readAgyDefaultModel(home)
	}
	return q, nil
}

// readAgyDefaultModel 读 agy 设置（~/.gemini/antigravity-cli/settings.json）里的默认模型显示名；读不到返回空。
func readAgyDefaultModel(home string) string {
	b, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"))
	if err != nil {
		return ""
	}
	var st struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(b, &st) != nil {
		return ""
	}
	return strings.TrimSpace(st.Model)
}

// parseAgyGroupModels 从组说明「Models within this group: A, B, C」取模型显示名。
func parseAgyGroupModels(desc string) []string {
	const marker = "Models within this group:"
	i := strings.Index(desc, marker)
	if i < 0 {
		return nil
	}
	var out []string
	for _, m := range strings.Split(desc[i+len(marker):], ",") {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	return out
}

// ParseAgyUsageJSON 解析 agy usage --json：额度在 command.data.groups[].buckets[]，
// window 为 5h / weekly，remaining_fraction 为 0~1 剩余比例，reset_time 为 1970 纪元零点表示未开始计时。
// 只取比例与时间，不取账号信息与说明文字。
func ParseAgyUsageJSON(b []byte, now time.Time) (*protocol.AgyQuota, error) {
	var raw struct {
		Status  string `json:"status"`
		Command struct {
			Data struct {
				Groups []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					Buckets     []struct {
						ID        string   `json:"id"`
						Window    string   `json:"window"`
						Remaining *float64 `json:"remaining_fraction"`
						ResetTime string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("解析 agy usage 输出失败：%w", err)
	}
	if st := strings.TrimSpace(raw.Status); st != "" && !strings.EqualFold(st, "SUCCESS") {
		return nil, fmt.Errorf("agy usage 返回 %s", st)
	}
	q := &protocol.AgyQuota{CheckedAt: now}
	for _, g := range raw.Command.Data.Groups {
		grp := protocol.AgyQuotaGroup{Name: strings.TrimSpace(g.Name), Models: parseAgyGroupModels(g.Description)}
		for _, bk := range g.Buckets {
			win := strings.TrimSpace(bk.Window)
			if win == "" || bk.Remaining == nil {
				continue
			}
			rem := *bk.Remaining
			if rem < 0 {
				rem = 0
			}
			if rem > 1 {
				rem = 1
			}
			out := protocol.AgyQuotaBucket{Window: win, Remaining: rem}
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(bk.ResetTime)); err == nil && t.Unix() > 0 {
				tu := t.UTC()
				out.ResetAt = &tu
			}
			grp.Buckets = append(grp.Buckets, out)
		}
		if len(grp.Buckets) > 0 {
			q.Groups = append(q.Groups, grp)
		}
	}
	if len(q.Groups) == 0 {
		return nil, fmt.Errorf("agy usage 输出里没有额度数据")
	}
	return q, nil
}
