package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 分享（R-281）：计划、阶段、需求、会话挂到一个分享上，访客凭带名字的链接免登录只读访问。

// 分享状态，按 expires_at / revoked_at 推算。
const (
	ShareActive  = "active"  // 生效中
	ShareExpired = "expired" // 已失效（到期）
	ShareRevoked = "revoked" // 已撤回
)

// 挂载项的类别。
const (
	ShareKindPlan    = "plan"
	ShareKindStage   = "stage"
	ShareKindReq     = "req"
	ShareKindSession = "session"
	// 资源库（R-365）：批次、类别（ref 是「项目 ID/名称」）、单个素材（ref 是素材 ID）
	ShareKindAssetBatch = "asset_batch"
	ShareKindAssetCat   = "asset_cat"
	ShareKindAsset      = "asset"
)

// 访客链接的权限档（R-365）。
const (
	PermView    = "view"    // 只看
	PermComment = "comment" // 可留言（默认）
	PermUpload  = "upload"  // 可上传（含留言）
)

// PermRank 用来比较权限档：只看 < 可留言 < 可上传；不认识的按只看。
func PermRank(p string) int {
	switch p {
	case PermComment:
		return 1
	case PermUpload:
		return 2
	}
	return 0
}

// ValidPerm 判断权限档是否合法。
func ValidPerm(p string) bool { return p == PermView || p == PermComment || p == PermUpload }

// AssetScopeRef 拼资源库批次 / 类别挂载项的 ref。
func AssetScopeRef(projectID, name string) string { return projectID + "/" + name }

// SplitAssetScopeRef 拆开「项目 ID/名称」。
func SplitAssetScopeRef(ref string) (projectID, name string, ok bool) {
	i := strings.IndexByte(ref, '/')
	if i <= 0 || i == len(ref)-1 {
		return "", "", false
	}
	return ref[:i], ref[i+1:], true
}

// Share 是一个分享。
type Share struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	ProjectID   string     `json:"project_id,omitempty"`
	HasPassword bool       `json:"has_password" doc:"设了访问密码（所有链接共用）"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty" doc:"到期时间；省略表示永久"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty" doc:"撤回的时间；重新启用时清除"`
	Status      string     `json:"status" enum:"active,expired,revoked" doc:"active 生效中 / expired 已失效（到期）/ revoked 已撤回"`
	// AllowDownload：访客能下载素材原文件（R-365），默认关；关时访客页不显示下载按钮，带 download 的请求也拒绝
	AllowDownload bool `json:"allow_download"`
	// Addr：这个分享的链接用哪个地址发出（R-636）。空 = 老分享，照旧（填了分享地址用分享地址，否则对外地址）
	Addr      string      `json:"addr" enum:",share,public,accel" doc:"链接用哪个地址发出（R-636）：share 分享地址 / public 对外地址 / accel 加速地址（入口仍是对外地址，页面文件从加速地址加载）；空表示照旧"`
	Items     []ShareItem `json:"items"`
	Links     []ShareLink `json:"links"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`

	PasswordHash string `json:"-"`
}

// ShareItem 是分享上的一个挂载项。
type ShareItem struct {
	Kind string `json:"kind" enum:"plan,stage,req,session,asset_batch,asset_cat,asset"`
	// Ref：计划 / 阶段 / 需求的 ID，会话键。写入时计划、需求也可以写编号（P-x / R-x）
	Ref      string `json:"ref"`
	Auto     bool   `json:"auto" doc:"包含以后新增的：计划后来新增的阶段和需求、阶段后来放进的需求、需求后来关联的会话自动纳入"`
	Excluded bool   `json:"excluded" doc:"被单独取消：上级开着「包含以后新增的」也不会把它带回来"`
	// Cap：单个素材没开「包含以后新增的」时只给到这一版（挂上时的最新版本）；0 = 不限。由纸鸢填，写入时不用传
	Cap int `json:"cap,omitempty"`
}

// ShareLink 是一个访客的链接。
type ShareLink struct {
	ID          string     `json:"id"`
	ShareID     string     `json:"share_id"`
	Name        string     `json:"name"`
	Token       string     `json:"token"`
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	LastVisitAt *time.Time `json:"last_visit_at,omitempty"`
	Visits      int        `json:"visits"`
	// 资源库分享（R-365）
	Perm           string     `json:"perm" enum:"view,comment,upload" doc:"view 只看 / comment 可留言 / upload 可上传（含留言）"`
	Downloads      int        `json:"downloads" doc:"下载素材原文件的次数"`
	LastDownloadAt *time.Time `json:"last_download_at,omitempty"`
	Comments       int        `json:"comments" doc:"这条链接写过的留言条数（不含上传）"`
	Uploads        int        `json:"uploads" doc:"这条链接上传过的文件个数"`
	// 访客讨论共用邀请（R-582）
	Shared     bool   `json:"shared,omitempty" doc:"共用邀请：谁拿到都能加入、首次进入自己起名"`
	MaxGuests  int    `json:"max_guests,omitempty" doc:"共用邀请的人数上限；0 表示不限"`
	FromLinkID string `json:"from_link_id,omitempty" doc:"经哪条共用邀请加入生成的个人链接"`
	AIOnly     bool   `json:"ai_only,omitempty" doc:"仅用于加入 AI：从访客本人链接派生，不能在网页以本人身份发言"`
}

// StatusAt 推算分享在某时刻的状态。
func (x Share) StatusAt(t time.Time) string {
	switch {
	case x.RevokedAt != nil:
		return ShareRevoked
	case x.ExpiresAt != nil && !t.Before(*x.ExpiresAt):
		return ShareExpired
	}
	return ShareActive
}

const shareSelect = `SELECT id, name, COALESCE(project_id, ''), password_hash, expires_at, revoked_at, allow_download, created_at, updated_at, addr FROM shares`

func scanShare(row interface{ Scan(...any) error }) (Share, error) {
	var x Share
	var exp, rev, created, updated string
	if err := row.Scan(&x.ID, &x.Name, &x.ProjectID, &x.PasswordHash, &exp, &rev, &x.AllowDownload, &created, &updated, &x.Addr); err != nil {
		return x, err
	}
	x.HasPassword = x.PasswordHash != ""
	x.ExpiresAt = parseNullTS(sql.NullString{String: exp, Valid: exp != ""})
	x.RevokedAt = parseNullTS(sql.NullString{String: rev, Valid: rev != ""})
	x.CreatedAt, x.UpdatedAt = parseTS(created), parseTS(updated)
	x.Status = x.StatusAt(time.Now())
	x.Items, x.Links = []ShareItem{}, []ShareLink{}
	return x, nil
}

// NormShareItems 整理挂载项：计划、需求的编号换成 ID，阶段、会话核对存在；同一项只留一条。
// 单个素材（R-365）：编号 A-x 换成 ID；没开「包含以后新增的」时记下版本上限——prev（修改前的挂载项）里有就沿用，没有就取现在的最新版本。
func (s *Store) NormShareItems(ctx context.Context, items []ShareItem, prev ...ShareItem) ([]ShareItem, error) {
	out := []ShareItem{}
	seen := map[string]bool{}
	caps := map[string]int{}
	for _, it := range prev {
		if it.Kind == ShareKindAsset && it.Cap > 0 {
			caps[it.Ref] = it.Cap
		}
	}
	for _, it := range items {
		ref := strings.TrimSpace(it.Ref)
		var err error
		it.Cap = 0
		switch it.Kind {
		case ShareKindAssetBatch, ShareKindAssetCat:
			col := "batch"
			if it.Kind == ShareKindAssetCat {
				col = "category"
			}
			pid, name, ok := SplitAssetScopeRef(ref)
			if !ok {
				err = ErrNotFound
				break
			}
			err = s.db.QueryRowContext(ctx, `SELECT a.id FROM assets a WHERE a.project_id = ? AND `+assetScopeCond(col), assetScopeArgs(pid, col, name)...).Scan(new(string))
		case ShareKindAsset:
			var d AssetDetail
			if d, err = s.GetAsset(ctx, ref); err == nil {
				ref = d.ID
				if !it.Auto && !it.Excluded {
					it.Cap = d.Version
					if c, ok := caps[ref]; ok && c <= d.Version {
						it.Cap = c
					}
				}
			}
		case ShareKindPlan:
			var p Plan
			if p, err = s.GetPlan(ctx, ref); err == nil {
				ref = p.ID
			}
		case ShareKindReq:
			var r Requirement
			if r, err = s.GetRequirement(ctx, ref); err == nil {
				ref = r.ID
			}
		case ShareKindStage:
			err = s.db.QueryRowContext(ctx, `SELECT id FROM plan_stages WHERE id = ?`, ref).Scan(&ref)
		case ShareKindSession:
			err = s.db.QueryRowContext(ctx, `SELECT key FROM sessions WHERE key = ?`, ref).Scan(&ref)
		default:
			return nil, fmt.Errorf("不认识的挂载类别：%s", it.Kind)
		}
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("要分享的内容不存在：%s", it.Ref)
		}
		if err != nil {
			return nil, err
		}
		k := it.Kind + "|" + ref
		if seen[k] {
			continue
		}
		seen[k] = true
		it.Ref = ref
		if it.Kind == ShareKindSession {
			it.Auto = false // 会话下面没有再挂的
		}
		out = append(out, it)
	}
	return out, nil
}

// CreateShare 新建分享，items 应已整理（NormShareItems）。
func (s *Store) CreateShare(ctx context.Context, x Share, items []ShareItem) (Share, error) {
	x.ID = protocol.NewID()
	n := now()
	err := s.tx(ctx, func(t *sql.Tx) error {
		if _, err := t.ExecContext(ctx, `INSERT INTO shares(id, name, project_id, password_hash, expires_at, allow_download, created_at, updated_at, addr) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			x.ID, x.Name, nullStr(x.ProjectID), x.PasswordHash, tsOrEmpty(x.ExpiresAt), x.AllowDownload, n, n, x.Addr); err != nil {
			return err
		}
		return setShareItems(ctx, t, x.ID, items)
	})
	if err != nil {
		return x, err
	}
	return s.GetShare(ctx, x.ID)
}

func tsOrEmpty(t *time.Time) string {
	if t == nil {
		return ""
	}
	return ts(*t)
}

func setShareItems(ctx context.Context, t *sql.Tx, id string, items []ShareItem) error {
	if _, err := t.ExecContext(ctx, `DELETE FROM share_items WHERE share_id = ?`, id); err != nil {
		return err
	}
	for _, it := range items {
		if _, err := t.ExecContext(ctx, `INSERT INTO share_items(share_id, kind, ref, auto, excluded, cap) VALUES(?, ?, ?, ?, ?, ?)`, id, it.Kind, it.Ref, it.Auto, it.Excluded, it.Cap); err != nil {
			return err
		}
	}
	return nil
}

// ShareUpdate 是对分享的修改；nil 表示不改。
type ShareUpdate struct {
	Name          *string
	PasswordHash  *string // "" = 去掉密码
	ExpiresAt     **time.Time
	Items         []ShareItem // nil = 不改；空切片 = 清空
	AllowDownload *bool
	Addr          *string // 链接用哪个地址发出（R-636）
}

// UpdateShare 修改分享。
func (s *Store) UpdateShare(ctx context.Context, id string, u ShareUpdate) (Share, error) {
	if _, err := s.GetShare(ctx, id); err != nil {
		return Share{}, err
	}
	err := s.tx(ctx, func(t *sql.Tx) error {
		set := func(col string, v any) error {
			_, err := t.ExecContext(ctx, `UPDATE shares SET `+col+` = ?, updated_at = ? WHERE id = ?`, v, now(), id)
			return err
		}
		if u.Name != nil {
			if err := set("name", *u.Name); err != nil {
				return err
			}
		}
		if u.PasswordHash != nil {
			if err := set("password_hash", *u.PasswordHash); err != nil {
				return err
			}
		}
		if u.ExpiresAt != nil {
			if err := set("expires_at", tsOrEmpty(*u.ExpiresAt)); err != nil {
				return err
			}
		}
		if u.AllowDownload != nil {
			if err := set("allow_download", *u.AllowDownload); err != nil {
				return err
			}
		}
		if u.Addr != nil {
			if err := set("addr", *u.Addr); err != nil {
				return err
			}
		}
		if u.Items != nil {
			if err := setShareItems(ctx, t, id, u.Items); err != nil {
				return err
			}
			return set("updated_at", now())
		}
		return nil
	})
	if err != nil {
		return Share{}, err
	}
	return s.GetShare(ctx, id)
}

// SetShareRevoked 撤回 / 重新启用分享。
func (s *Store) SetShareRevoked(ctx context.Context, id string, revoked bool) error {
	v := ""
	if revoked {
		v = now()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE shares SET revoked_at = ?, updated_at = ? WHERE id = ?`, v, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteShare 删除分享和它的全部链接。
func (s *Store) DeleteShare(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM shares WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetShare 读取分享，带挂载项和链接。
func (s *Store) GetShare(ctx context.Context, id string) (Share, error) {
	x, err := scanShare(s.db.QueryRowContext(ctx, shareSelect+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	if err != nil {
		return x, err
	}
	if x.Items, err = s.shareItems(ctx, id); err != nil {
		return x, err
	}
	x.Links, err = s.shareLinks(ctx, `WHERE share_id = ? ORDER BY created_at`, id)
	return x, err
}

// ListShares 列出全部分享（新的在前），带挂载项和链接。
func (s *Store) ListShares(ctx context.Context) ([]Share, error) {
	rows, err := s.db.QueryContext(ctx, shareSelect+` ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	out := []Share{}
	for rows.Next() {
		x, err := scanShare(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Items, err = s.shareItems(ctx, out[i].ID); err != nil {
			return nil, err
		}
		if out[i].Links, err = s.shareLinks(ctx, `WHERE share_id = ? ORDER BY created_at`, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) shareItems(ctx context.Context, id string) ([]ShareItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, ref, auto, excluded, cap FROM share_items WHERE share_id = ? ORDER BY rowid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareItem{}
	for rows.Next() {
		var it ShareItem
		if err := rows.Scan(&it.Kind, &it.Ref, &it.Auto, &it.Excluded, &it.Cap); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

const linkSelect = `SELECT id, share_id, name, token, created_at, revoked_at, last_visit_at, visits, perm, downloads, last_download_at,
	shared, max_guests, from_link_id, ai_only,
	(SELECT COUNT(*) FROM share_comments c WHERE c.link_id = share_links.id AND c.file_id = ''),
	(SELECT COUNT(*) FROM share_comments c WHERE c.link_id = share_links.id AND c.file_id <> '') FROM share_links `

func (s *Store) shareLinks(ctx context.Context, where string, args ...any) ([]ShareLink, error) {
	rows, err := s.db.QueryContext(ctx, linkSelect+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareLink{}
	for rows.Next() {
		var l ShareLink
		var created, rev, visit, dl string
		if err := rows.Scan(&l.ID, &l.ShareID, &l.Name, &l.Token, &created, &rev, &visit, &l.Visits, &l.Perm, &l.Downloads, &dl, &l.Shared, &l.MaxGuests, &l.FromLinkID, &l.AIOnly, &l.Comments, &l.Uploads); err != nil {
			return nil, err
		}
		l.LastDownloadAt = parseNullTS(sql.NullString{String: dl, Valid: dl != ""})
		l.CreatedAt = parseTS(created)
		l.RevokedAt = parseNullTS(sql.NullString{String: rev, Valid: rev != ""})
		l.LastVisitAt = parseNullTS(sql.NullString{String: visit, Valid: visit != ""})
		out = append(out, l)
	}
	return out, rows.Err()
}

// CreateShareLink 给分享加一条访客链接；perm 为空时是「可留言」。
func (s *Store) CreateShareLink(ctx context.Context, shareID, name, token, perm string) (ShareLink, error) {
	return s.createShareLink(ctx, shareID, name, token, perm, false, 0, "", false)
}

// CreateSharedShareLink 给分享加一条共用邀请链接（R-582）；maxGuests 为 0 表示不限人数。
func (s *Store) CreateSharedShareLink(ctx context.Context, shareID, name, token, perm string, maxGuests int) (ShareLink, error) {
	if maxGuests < 0 {
		maxGuests = 0
	}
	return s.createShareLink(ctx, shareID, name, token, perm, true, maxGuests, "", false)
}

// CreateShareLinkFrom 为经共用邀请加入的访客签发一条个人链接（R-582）。
func (s *Store) CreateShareLinkFrom(ctx context.Context, shareID, name, token, perm, fromLinkID string) (ShareLink, error) {
	return s.createShareLink(ctx, shareID, name, token, perm, false, 0, fromLinkID, false)
}

// CreateAIOnlyShareLink 从本人链接派生一条仅用于 AI 接入的链接（R-633）。
func (s *Store) CreateAIOnlyShareLink(ctx context.Context, shareID, name, token, perm, fromLinkID string) (ShareLink, error) {
	return s.createShareLink(ctx, shareID, name, token, perm, false, 0, fromLinkID, true)
}

// FindAIOnlyShareLink 查找某条本人链接下已派生且未撤回的专属 AI 接入链接（R-633）。
func (s *Store) FindAIOnlyShareLink(ctx context.Context, shareID, fromLinkID string) (ShareLink, error) {
	if fromLinkID == "" {
		return ShareLink{}, ErrNotFound
	}
	ls, err := s.shareLinks(ctx, `WHERE share_id = ? AND from_link_id = ? AND ai_only = 1 AND revoked_at = '' ORDER BY created_at DESC LIMIT 1`, shareID, fromLinkID)
	if err != nil {
		return ShareLink{}, err
	}
	if len(ls) == 0 {
		return ShareLink{}, ErrNotFound
	}
	return ls[0], nil
}

func (s *Store) createShareLink(ctx context.Context, shareID, name, token, perm string, shared bool, maxGuests int, fromLinkID string, aiOnly bool) (ShareLink, error) {
	if _, err := s.GetShare(ctx, shareID); err != nil {
		return ShareLink{}, err
	}
	if perm == "" {
		perm = PermComment
	}
	if !ValidPerm(perm) {
		return ShareLink{}, fmt.Errorf("不认识的权限：%s", perm)
	}
	id := protocol.NewID()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO share_links(id, share_id, name, token, perm, shared, max_guests, from_link_id, ai_only, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, shareID, name, token, perm, shared, maxGuests, fromLinkID, aiOnly, now()); err != nil {
		return ShareLink{}, err
	}
	return s.GetShareLink(ctx, shareID, id)
}

// UpdateShareLinkMaxGuests 修改共用邀请的人数上限（R-582；0 表示不限）。
func (s *Store) UpdateShareLinkMaxGuests(ctx context.Context, shareID, id string, maxGuests int) (ShareLink, error) {
	if _, err := s.GetShareLink(ctx, shareID, id); err != nil {
		return ShareLink{}, err
	}
	if maxGuests < 0 {
		maxGuests = 0
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE share_links SET max_guests = ? WHERE share_id = ? AND id = ?`, maxGuests, shareID, id); err != nil {
		return ShareLink{}, err
	}
	return s.GetShareLink(ctx, shareID, id)
}

// GetShareLink 读取分享下的一条链接。
func (s *Store) GetShareLink(ctx context.Context, shareID, id string) (ShareLink, error) {
	ls, err := s.shareLinks(ctx, `WHERE share_id = ? AND id = ?`, shareID, id)
	if err != nil {
		return ShareLink{}, err
	}
	if len(ls) == 0 {
		return ShareLink{}, ErrNotFound
	}
	return ls[0], nil
}

// ShareLinkByToken 按 token 找链接；找不到返回 ErrNotFound。
func (s *Store) ShareLinkByToken(ctx context.Context, token string) (ShareLink, error) {
	if token == "" {
		return ShareLink{}, ErrNotFound
	}
	ls, err := s.shareLinks(ctx, `WHERE token = ?`, token)
	if err != nil {
		return ShareLink{}, err
	}
	if len(ls) == 0 {
		return ShareLink{}, ErrNotFound
	}
	return ls[0], nil
}

// UpdateShareLink 改链接的名字、权限档，或撤回 / 恢复；nil / 空表示不改。
func (s *Store) UpdateShareLink(ctx context.Context, shareID, id string, name *string, revoked *bool, perm ...string) (ShareLink, error) {
	if _, err := s.GetShareLink(ctx, shareID, id); err != nil {
		return ShareLink{}, err
	}
	if len(perm) > 0 && perm[0] != "" {
		if !ValidPerm(perm[0]) {
			return ShareLink{}, fmt.Errorf("不认识的权限：%s", perm[0])
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE share_links SET perm = ? WHERE id = ?`, perm[0], id); err != nil {
			return ShareLink{}, err
		}
	}
	if name != nil {
		if _, err := s.db.ExecContext(ctx, `UPDATE share_links SET name = ? WHERE id = ?`, *name, id); err != nil {
			return ShareLink{}, err
		}
	}
	if revoked != nil {
		v := ""
		if *revoked {
			v = now()
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE share_links SET revoked_at = ? WHERE id = ?`, v, id); err != nil {
			return ShareLink{}, err
		}
	}
	return s.GetShareLink(ctx, shareID, id)
}

// DeleteShareLink 删除一条链接。
func (s *Store) DeleteShareLink(ctx context.Context, shareID, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM share_links WHERE share_id = ? AND id = ?`, shareID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchShareLink 记一次访问。
func (s *Store) TouchShareLink(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE share_links SET visits = visits + 1, last_visit_at = ? WHERE id = ?`, now(), id)
	return err
}

// CountShareDownload 记一次素材原文件下载（R-365）。
func (s *Store) CountShareDownload(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE share_links SET downloads = downloads + 1, last_download_at = ? WHERE id = ?`, now(), id)
	return err
}

// ---------- 分享范围 ----------

// ShareScope 是一个分享实际包含的内容：挂载项展开「包含以后新增的」、去掉单独取消的之后的结果。
type ShareScope struct {
	Plans    map[string]bool // 计划 ID
	Stages   map[string]bool // 阶段 ID
	Reqs     map[string]bool // 需求 ID
	Sessions map[string]bool // 会话键
	// 资源库（R-365）：素材 ID → 版本上限（0 = 不限，以后的新版本也给）；批次、类别是明确挂上的（ref 同挂载项）
	Assets       map[string]int
	AssetBatches map[string]bool
	AssetCats    map[string]bool
}

// AssetVisible：素材的第 v 版在不在分享里。
func (sc ShareScope) AssetVisible(id string, v int) bool {
	c, ok := sc.Assets[id]
	return ok && (c == 0 || v <= c)
}

// NewShareScope 是空的分享范围。
func NewShareScope() ShareScope {
	return ShareScope{Plans: map[string]bool{}, Stages: map[string]bool{}, Reqs: map[string]bool{}, Sessions: map[string]bool{},
		Assets: map[string]int{}, AssetBatches: map[string]bool{}, AssetCats: map[string]bool{}}
}

// HasReq 判断需求在不在分享里。
func (sc ShareScope) HasReq(id string) bool { return sc.Reqs[id] }

// ResolveShare 按挂载项算出分享实际包含的内容。
// 规则：明确挂上的项按自己的 auto；上级开着 auto 时，它下面现在和以后的项都算进来（也带着 auto 往下传），
// 除非那一项被单独取消（excluded）——单独取消的项连同只经由它带进来的下级都不算。
func (s *Store) ResolveShare(ctx context.Context, items []ShareItem) (ShareScope, error) {
	sc := NewShareScope()
	rows := map[string]ShareItem{}
	for _, it := range items {
		rows[it.Kind+"|"+it.Ref] = it
	}
	// 明确挂上的项：included / auto
	type node struct{ in, auto bool }
	decide := func(kind, ref string, inherited bool) (node, bool) {
		if it, ok := rows[kind+"|"+ref]; ok {
			return node{!it.Excluded, !it.Excluded && it.Auto}, true
		}
		if inherited {
			return node{true, true}, true
		}
		return node{}, false
	}
	var autoPlans, autoStages, autoReqs []string
	for _, it := range items {
		if it.Kind == ShareKindPlan && !it.Excluded {
			if err := s.db.QueryRowContext(ctx, `SELECT id FROM plans WHERE id = ?`, it.Ref).Scan(new(string)); err != nil {
				continue
			}
			sc.Plans[it.Ref] = true
			if it.Auto {
				autoPlans = append(autoPlans, it.Ref)
			}
		}
	}
	// 阶段：明确挂上的 + 开着 auto 的计划下面的
	stageIn := map[string]bool{} // 阶段 ID → 经由 auto 计划带进来
	if err := s.idPairs(ctx, `SELECT id, plan_id FROM plan_stages WHERE plan_id IN `, autoPlans, func(id, _ string) { stageIn[id] = true }); err != nil {
		return sc, err
	}
	for _, it := range items {
		if it.Kind == ShareKindStage {
			if err := s.db.QueryRowContext(ctx, `SELECT id FROM plan_stages WHERE id = ?`, it.Ref).Scan(new(string)); err == nil {
				if _, ok := stageIn[it.Ref]; !ok {
					stageIn[it.Ref] = false
				}
			}
		}
	}
	for id, inh := range stageIn {
		if n, ok := decide(ShareKindStage, id, inh); ok && n.in {
			sc.Stages[id] = true
			if n.auto {
				autoStages = append(autoStages, id)
			}
		}
	}
	// 需求：明确挂上的 + 开着 auto 的阶段里的
	reqIn := map[string]bool{}
	if err := s.idPairs(ctx, `SELECT id, stage_id FROM requirements WHERE stage_id IN `, autoStages, func(id, _ string) { reqIn[id] = true }); err != nil {
		return sc, err
	}
	for _, it := range items {
		if it.Kind == ShareKindReq {
			if err := s.db.QueryRowContext(ctx, `SELECT id FROM requirements WHERE id = ?`, it.Ref).Scan(new(string)); err == nil {
				if _, ok := reqIn[it.Ref]; !ok {
					reqIn[it.Ref] = false
				}
			}
		}
	}
	for id, inh := range reqIn {
		if n, ok := decide(ShareKindReq, id, inh); ok && n.in {
			sc.Reqs[id] = true
			if n.auto {
				autoReqs = append(autoReqs, id)
			}
		}
	}
	// 会话：明确挂上的 + 开着 auto 的需求关联的
	sessIn := map[string]bool{}
	if err := s.idPairs(ctx, `SELECT session_key, requirement_id FROM requirement_sessions WHERE requirement_id IN `, autoReqs, func(key, _ string) { sessIn[key] = true }); err != nil {
		return sc, err
	}
	for _, it := range items {
		if it.Kind == ShareKindSession {
			if err := s.db.QueryRowContext(ctx, `SELECT key FROM sessions WHERE key = ?`, it.Ref).Scan(new(string)); err == nil {
				if _, ok := sessIn[it.Ref]; !ok {
					sessIn[it.Ref] = false
				}
			}
		}
	}
	for key, inh := range sessIn {
		if n, ok := decide(ShareKindSession, key, inh); ok && n.in {
			sc.Sessions[key] = true
		}
	}
	// 资源库（R-365）：批次、类别和计划一样是最上层；开着 auto 时下面现在和以后的素材都算（不限版本）
	assetIn := map[string]bool{}
	for _, it := range items {
		if (it.Kind != ShareKindAssetBatch && it.Kind != ShareKindAssetCat) || it.Excluded {
			continue
		}
		pid, name, ok := SplitAssetScopeRef(it.Ref)
		if !ok {
			continue
		}
		col := "batch"
		if it.Kind == ShareKindAssetCat {
			col = "category"
			sc.AssetCats[it.Ref] = true
		} else {
			sc.AssetBatches[it.Ref] = true
		}
		if !it.Auto {
			continue
		}
		rs, err := s.db.QueryContext(ctx, `SELECT a.id FROM assets a WHERE a.project_id = ? AND `+assetScopeCond(col), assetScopeArgs(pid, col, name)...)
		if err != nil {
			return sc, err
		}
		for rs.Next() {
			var id string
			if err := rs.Scan(&id); err != nil {
				rs.Close()
				return sc, err
			}
			assetIn[id] = true
		}
		rs.Close()
	}
	// R-380：批次 / 类别里被取代的素材，取代它的那件（和它的变体）也算——迁移成新 id 后不带这个批次也照常能看
	if len(assetIn) > 0 {
		add, err := s.replacementsOf(ctx, assetIn)
		if err != nil {
			return sc, err
		}
		for _, id := range add {
			assetIn[id] = true
		}
	}
	for _, it := range items {
		if it.Kind == ShareKindAsset {
			if _, ok := assetIn[it.Ref]; !ok {
				if err := s.db.QueryRowContext(ctx, `SELECT id FROM assets WHERE id = ?`, it.Ref).Scan(new(string)); err == nil {
					assetIn[it.Ref] = false
				}
			}
		}
	}
	for id, inh := range assetIn {
		n, ok := decide(ShareKindAsset, id, inh)
		if !ok || !n.in {
			continue
		}
		c := 0
		if it, ok := rows[ShareKindAsset+"|"+id]; ok && !n.auto {
			c = it.Cap // 没开 auto：只给到挂上时的那一版
		}
		sc.Assets[id] = c
	}
	return sc, nil
}

// idPairs 对 ids 分批跑 `... IN (?, ...)`，每行两列交给 fn。
func (s *Store) idPairs(ctx context.Context, q string, ids []string, fn func(a, b string)) error {
	for len(ids) > 0 {
		n := min(len(ids), 500)
		batch := ids[:n]
		ids = ids[n:]
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		rows, err := s.db.QueryContext(ctx, q+`(?`+strings.Repeat(", ?", len(batch)-1)+`)`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var a, b sql.NullString
			if err := rows.Scan(&a, &b); err != nil {
				rows.Close()
				return err
			}
			fn(a.String, b.String)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// ---------- 最近动态 ----------

// ShareActivity 是分享概览里「最近动态」的一条：只收有明确记录的事件（原则 11）。
type ShareActivity struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind" enum:"status,evidence,review,decision,answer,comment,link" doc:"status 改状态 / evidence 提交证据 / review 评审意见 / decision 提决策 / answer 决策作答 / comment 留言 / link 关联会话"`
	Req  string    `json:"req" doc:"需求编号 R-x"`
	Dec  string    `json:"dec,omitempty" doc:"决策 / 留言编号 D-x"`
	From string    `json:"from,omitempty" doc:"改状态：原状态"`
	To   string    `json:"to,omitempty" doc:"改状态：新状态"`
	// 谁做的：user 你 / agent 会话 / system 纸鸢
	Actor string `json:"actor" enum:"user,agent,system"`
	Role  string `json:"role,omitempty" doc:"会话当时的身份"`
	By    string `json:"by,omitempty" doc:"会话当时的标题快照"`
	// Session：做这件事的会话键；会话不在分享里时为空
	Session string `json:"session,omitempty"`
	Text    string `json:"text,omitempty" doc:"一句话：证据结论、决策问题、留言第一行（截断）"`
}

// ShareActivities 取几条需求最近的明确记录，新的在前。
func (s *Store) ShareActivities(ctx context.Context, reqIDs []string, limit int) ([]ShareActivity, error) {
	if len(reqIDs) == 0 {
		return []ShareActivity{}, nil
	}
	var out []ShareActivity
	in := func() (string, []any) {
		args := make([]any, len(reqIDs))
		for i, id := range reqIDs {
			args[i] = id
		}
		return `(?` + strings.Repeat(", ?", len(reqIDs)-1) + `)`, args
	}
	ph, args := in()
	lim := fmt.Sprintf(" ORDER BY at DESC LIMIT %d", limit)
	q := func(sqlq string, scan func(*sql.Rows) (ShareActivity, error)) error {
		rows, err := s.db.QueryContext(ctx, sqlq+lim, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, a)
		}
		return rows.Err()
	}
	// 改状态
	if err := q(`SELECT c.at AS at, r.seq, c.from_status, c.to_status, c.actor, c.session_key, c.role, c.session_title FROM status_changes c JOIN requirements r ON r.id = c.requirement_id WHERE c.requirement_id IN `+ph,
		func(rows *sql.Rows) (ShareActivity, error) {
			var a ShareActivity
			var at string
			var seq int
			err := rows.Scan(&at, &seq, &a.From, &a.To, &a.Actor, &a.Session, &a.Role, &a.By)
			a.At, a.Kind, a.Req = parseTS(at), "status", reqCode(seq)
			return a, err
		}); err != nil {
		return nil, err
	}
	// 证据与评审意见（作废的不算）
	if err := q(`SELECT e.created_at AS at, r.seq, e.kind, COALESCE(e.session_key, ''), e.role, e.session_title, e.summary FROM evidence e JOIN requirements r ON r.id = e.requirement_id WHERE e.voided = 0 AND e.requirement_id IN `+ph,
		func(rows *sql.Rows) (ShareActivity, error) {
			var a ShareActivity
			var at, kind string
			var seq int
			err := rows.Scan(&at, &seq, &kind, &a.Session, &a.Role, &a.By, &a.Text)
			a.At, a.Kind, a.Req, a.Actor = parseTS(at), "evidence", reqCode(seq), "agent"
			if kind == "review" {
				a.Kind = "review"
			}
			if a.Session == "" {
				a.Actor = "user"
			}
			return a, err
		}); err != nil {
		return nil, err
	}
	// 决策：提出、作答；留言
	if err := q(`SELECT x.created_at AS at, r.seq, x.seq, x.kind, COALESCE(x.origin_session, ''), x.assigned_by, x.from_role, x.by_title, x.question, x.answer FROM decisions x JOIN requirements r ON r.id = x.requirement_id
		WHERE x.kind IN ('decision', 'comment') AND x.requirement_id IN `+ph,
		func(rows *sql.Rows) (ShareActivity, error) {
			var a ShareActivity
			var at, kind, origin, by, question, answer string
			var rseq, dseq int
			err := rows.Scan(&at, &rseq, &dseq, &kind, &origin, &by, &a.Role, &a.By, &question, &answer)
			a.At, a.Req, a.Dec = parseTS(at), reqCode(rseq), decCode(dseq)
			if kind == KindComment {
				a.Kind, a.Session, a.Text = "comment", by, answer
			} else {
				a.Kind, a.Session, a.Text = "decision", origin, question
			}
			a.Actor = "agent"
			if a.Session == "" {
				a.Actor = "user"
			}
			return a, err
		}); err != nil {
		return nil, err
	}
	if err := q(`SELECT x.answered_at AS at, r.seq, x.seq, x.proxy_by FROM decisions x JOIN requirements r ON r.id = x.requirement_id
		WHERE x.kind = 'decision' AND x.answered_at IS NOT NULL AND x.answered_at <> '' AND x.requirement_id IN `+ph,
		func(rows *sql.Rows) (ShareActivity, error) {
			var a ShareActivity
			var at, proxy string
			var rseq, dseq int
			err := rows.Scan(&at, &rseq, &dseq, &proxy)
			a.At, a.Kind, a.Req, a.Dec, a.Actor = parseTS(at), "answer", reqCode(rseq), decCode(dseq), "user"
			if proxy != "" {
				a.Actor, a.Session, a.Role = "agent", proxy, "aide"
			}
			return a, err
		}); err != nil {
		return nil, err
	}
	// 关联会话
	if err := q(`SELECT l.linked_at AS at, r.seq, l.session_key, COALESCE(x.role, ''), COALESCE(x.title, '') FROM requirement_sessions l JOIN requirements r ON r.id = l.requirement_id LEFT JOIN sessions x ON x.key = l.session_key WHERE l.requirement_id IN `+ph,
		func(rows *sql.Rows) (ShareActivity, error) {
			var a ShareActivity
			var at string
			var seq int
			err := rows.Scan(&at, &seq, &a.Session, &a.Role, &a.By)
			a.At, a.Kind, a.Req, a.Actor = parseTS(at), "link", reqCode(seq), "agent"
			return a, err
		}); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	if len(out) > limit {
		out = out[:limit]
	}
	for i := range out {
		out[i].Text = shareLine(out[i].Text, 80)
	}
	if out == nil {
		out = []ShareActivity{}
	}
	return out, nil
}

// shareLine 取第一行并截到 n 个字。
func shareLine(s string, n int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if r := []rune(s); len(r) > n {
		s = string(r[:n]) + "…"
	}
	return s
}

// ReqSessionLinks 返回几条需求关联的会话：会话键 → 需求 ID 列表。
func (s *Store) ReqSessionLinks(ctx context.Context, reqIDs []string) (map[string][]string, error) {
	out := map[string][]string{}
	err := s.idPairs(ctx, `SELECT session_key, requirement_id FROM requirement_sessions WHERE requirement_id IN `, reqIDs, func(key, rid string) {
		out[key] = append(out[key], rid)
	})
	return out, err
}

// GuestDecisionKinds 是访客在需求里看得到的决策类别：决策本身，以及需求时间线上的修改意见、留言、修改、放行、指派等记录。
// 团队消息、送达批次、身份变更这类会话之间的往来不给访客看。
var GuestDecisionKinds = []string{KindDecision, KindFeedback, KindNote, KindAssign, KindReviewTask, KindRelease, KindEdit, KindComment}

// ReqDecisions 列出需求上的决策（kind = decision），新的在前。
func (s *Store) ReqDecisions(ctx context.Context, reqID string) ([]Decision, error) {
	return s.queryDecs(ctx, decSelect+` WHERE x.requirement_id = ? AND x.kind = ? ORDER BY x.seq DESC`, reqID, KindDecision)
}

// GuestReqDecisions 列出需求上访客看得到的全部记录（GuestDecisionKinds：决策、留言、修改意见、修改、放行……），新的在前。
func (s *Store) GuestReqDecisions(ctx context.Context, reqID string) ([]Decision, error) {
	args := []any{reqID}
	for _, k := range GuestDecisionKinds {
		args = append(args, k)
	}
	return s.queryDecs(ctx, decSelect+` WHERE x.requirement_id = ? AND x.kind IN (?`+strings.Repeat(", ?", len(GuestDecisionKinds)-1)+`) ORDER BY x.seq DESC`, args...)
}

// FileOwner 是引用了某个附件的记录：需求（描述附图、证据）、决策（附图、表达块）或阶段（小结的表达块）。
type FileOwner struct {
	ReqID   string // 需求描述或证据里的
	DecReq  string // 决策所属的需求
	DecKind string
	StageID string
}

// FileOwners 找出引用了附件 id 的记录。附件 ID 是 ULID，按文字在 JSON 列里找。
func (s *Store) FileOwners(ctx context.Context, id string) ([]FileOwner, error) {
	if id == "" || strings.ContainsAny(id, `%_"\`) {
		return nil, nil
	}
	like := "%" + id + "%"
	var out []FileOwner
	scan := func(q string, args []any, fn func(a, b string) FileOwner) error {
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a, b sql.NullString
			if err := rows.Scan(&a, &b); err != nil {
				return err
			}
			out = append(out, fn(a.String, b.String))
		}
		return rows.Err()
	}
	if err := scan(`SELECT id, '' FROM requirements WHERE files LIKE ?`, []any{like}, func(a, _ string) FileOwner { return FileOwner{ReqID: a} }); err != nil {
		return nil, err
	}
	if err := scan(`SELECT requirement_id, '' FROM evidence WHERE files LIKE ? OR payload LIKE ?`, []any{like, like}, func(a, _ string) FileOwner { return FileOwner{ReqID: a} }); err != nil {
		return nil, err
	}
	if err := scan(`SELECT requirement_id, kind FROM decisions WHERE requirement_id IS NOT NULL AND (context_files LIKE ? OR option_files LIKE ? OR answer_files LIKE ? OR blocks LIKE ? OR points LIKE ?)`,
		[]any{like, like, like, like, like}, func(a, b string) FileOwner { return FileOwner{DecReq: a, DecKind: b} }); err != nil {
		return nil, err
	}
	// 原型的封面（R-197）：原型所属需求在分享里就能看
	if err := scan(`SELECT requirement_id, '' FROM prototypes WHERE cover_id = ? AND requirement_id <> ''`, []any{id}, func(a, _ string) FileOwner { return FileOwner{ReqID: a} }); err != nil {
		return nil, err
	}
	if err := scan(`SELECT id, '' FROM plan_stages WHERE summary_blocks LIKE ?`, []any{like}, func(a, _ string) FileOwner { return FileOwner{StageID: a} }); err != nil {
		return nil, err
	}
	return out, nil
}

// ShareLinkByID 按链接 ID 找链接（原型的访客地址用，R-197）；找不到返回 ErrNotFound。
func (s *Store) ShareLinkByID(ctx context.Context, id string) (ShareLink, error) {
	if id == "" {
		return ShareLink{}, ErrNotFound
	}
	ls, err := s.shareLinks(ctx, `WHERE id = ?`, id)
	if err != nil {
		return ShareLink{}, err
	}
	if len(ls) == 0 {
		return ShareLink{}, ErrNotFound
	}
	return ls[0], nil
}

// assetScopeCond：分享挂在批次 / 类别上时，哪些素材算在里面（R-376：按素材 id 推送的素材批次是多值，看 batches）。
func assetScopeCond(col string) string {
	if col == "batch" {
		return assetInBatch
	}
	return `a.category = ?`
}

func assetScopeArgs(pid, col, name string) []any {
	if col == "batch" {
		return []any{pid, name, name}
	}
	return []any{pid, name}
}
