package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-700：返工默认路由仅认同项目且在线活跃的提交者（排除 ended / lost / done / offline / 跨项目），
// 否则回退到同项目在线活跃主调度；连主调度也不在线时不送达。
func TestAssetReviewTargetRouting(t *testing.T) {
	e := newShareEnv(t)
	e.pushFixture()
	if _, err := e.st.DB().Exec(`UPDATE sessions SET project_id = 'p1' WHERE key IN (?, ?)`, e.pm, e.dev2); err != nil {
		t.Fatal(err)
	}
	a := store.Asset{ProjectID: "p1", Submitter: store.AssetSubmitter{Kind: store.SubmitterSession, Ref: e.dev1, Name: "分享后端"}}

	// 1. 同项目在线提交者优先
	key, as, _ := e.h.assetReviewTarget(e.ctx, a)
	if key != e.dev1 || as != store.SentToSubmitter {
		t.Fatalf("活跃提交者应优先：key=%s as=%s", key, as)
	}

	// 2. 提交者失联（lost）→ 回退在线主调度
	if _, err := e.st.DB().Exec(`UPDATE sessions SET state = ? WHERE key = ?`, store.StateLost, e.dev1); err != nil {
		t.Fatal(err)
	}
	if key, as, _ = e.h.assetReviewTarget(e.ctx, a); key != e.pm || as != store.SentToPM {
		t.Fatalf("失联提交者应回退主调度：key=%s as=%s", key, as)
	}

	// 3. 提交者已归档（done_at != ''）→ 回退在线主调度
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := e.st.DB().Exec(`UPDATE sessions SET state = 'idle', done_at = ? WHERE key = ?`, now, e.dev1); err != nil {
		t.Fatal(err)
	}
	if key, as, _ = e.h.assetReviewTarget(e.ctx, a); key != e.pm || as != store.SentToPM {
		t.Fatalf("已归档提交者应回退主调度：key=%s as=%s", key, as)
	}

	// 4. 提交者属于别的项目 → 回退本项目在线主调度
	if _, err := e.st.DB().Exec(`INSERT OR IGNORE INTO projects(id, name, created_at) VALUES('other', 'other', ?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE sessions SET done_at = '', project_id = 'other' WHERE key = ?`, e.dev1); err != nil {
		t.Fatal(err)
	}
	if key, as, _ = e.h.assetReviewTarget(e.ctx, a); key != e.pm || as != store.SentToPM {
		t.Fatalf("跨项目提交者应回退本项目主调度：key=%s as=%s", key, as)
	}

	// 5. 主调度也已空等下线（offline_at）或失联 → 无送达对象
	if _, err := e.st.DB().Exec(`UPDATE sessions SET offline_at = ? WHERE key = ?`, now, e.pm); err != nil {
		t.Fatal(err)
	}
	if key, as, _ = e.h.assetReviewTarget(e.ctx, a); key != "" || as != "" {
		t.Fatalf("主调度离线时不应再送达：key=%s as=%s", key, as)
	}
}

// R-700：单条审核支持 wip 直接通过 / 返工 / 标为待审；支持指定目标会话、仅记意见不送达、返工顺手建需求草稿。
func TestAssetSingleReviewR700(t *testing.T) {
	e := newShareEnv(t)
	e.pushFixture()
	if _, err := e.st.DB().Exec(`UPDATE sessions SET project_id = 'p1' WHERE key IN (?, ?, ?)`, e.dev1, e.dev2, e.pm); err != nil {
		t.Fatal(err)
	}
	png := e.assetFile("wip.png", "image/png", append(append([]byte{}, pngHead...), 'z'))
	pushWIP := func(key string) string {
		r, err := e.st.PushAssets(e.ctx, store.NewAssetPush{
			ProjectID: "p1", Batch: "W1", Status: store.AssetWIP,
			Submitter: store.AssetSubmitter{Kind: store.SubmitterSession, Ref: e.dev1, Name: "分享后端"},
			Items:     []protocol.AssetItem{{Key: key, Kind: protocol.AssetImage, Category: "概念图", File: &png}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return r.Items[0].Code
	}

	// 1. wip 标为待审：改状态、记审核记录、不发会话消息
	c1 := pushWIP("wip_pending")
	var out1 struct {
		Asset  store.AssetDetail `json:"asset"`
		Review store.AssetReview `json:"review"`
	}
	e.do(e.owner, "POST", "/api/assets/"+c1+"/review", map[string]any{"verdict": "pending", "from": "wip"}, &out1, 200)
	if out1.Asset.Status != store.AssetPending || out1.Review.Verdict != store.AssetPending || out1.Review.SentTo != "" {
		t.Fatalf("wip 标为待审：status=%s review=%+v", out1.Asset.Status, out1.Review)
	}
	if len(e.reviewMsgs(e.dev1)) != 0 {
		t.Fatalf("标为待审不应打扰会话：%d", len(e.reviewMsgs(e.dev1)))
	}

	// 2. wip 直接通过
	c2 := pushWIP("wip_approve")
	var out2 struct {
		Asset store.AssetDetail `json:"asset"`
	}
	e.do(e.owner, "POST", "/api/assets/"+c2+"/review", map[string]any{"verdict": "approved", "from": "wip"}, &out2, 200)
	if out2.Asset.Status != store.AssetApproved {
		t.Fatalf("wip 直接通过：%s", out2.Asset.Status)
	}

	// 3. wip 直接返工 + 指定 target_session（送到 dev2）
	c3 := pushWIP("wip_rework_target")
	var out3 struct {
		Asset  store.AssetDetail `json:"asset"`
		Review store.AssetReview `json:"review"`
	}
	e.do(e.owner, "POST", "/api/assets/"+c3+"/review", map[string]any{
		"verdict": "rework", "from": "wip", "comment": "换个配色", "target_session": e.dev2,
	}, &out3, 200)
	if out3.Asset.Status != store.AssetRework || out3.Review.SentTo != e.dev2 || out3.Review.SentAs != store.SentToManual {
		t.Fatalf("显式指定送达对象应送到 dev2：%+v", out3.Review)
	}
	if msgs := e.reviewMsgs(e.dev2); len(msgs) != 1 || !strings.Contains(msgs[0].Answer, "换个配色") {
		t.Fatalf("dev2 应收到返工意见：%+v", msgs)
	}

	// 4. 指定已失联会话应返回 400（文案使用「已结束或失联」，不用「不在线」）
	if _, err := e.st.DB().Exec(`UPDATE sessions SET state = ? WHERE key = ?`, store.StateLost, e.dev3); err != nil {
		t.Fatal(err)
	}
	_, rawLost := e.do(e.owner, "POST", "/api/assets/"+c1+"/review", map[string]any{
		"verdict": "rework", "comment": "测试失效目标", "target_session": e.dev3,
	}, nil, 400)
	if !strings.Contains(string(rawLost), "已结束或失联") || strings.Contains(string(rawLost), "不在线") {
		t.Fatalf("失联目标错误文案不符合规范：%s", rawLost)
	}

	// 4b. 指定跨项目活跃会话应返回 400 并拒绝修改素材状态（R-702）
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := e.st.DB().Exec(`INSERT OR IGNORE INTO projects(id, name, created_at) VALUES('p2', 'other-proj', ?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE sessions SET state = 'idle', project_id = 'p2' WHERE key = ?`, e.dev3); err != nil {
		t.Fatal(err)
	}
	_, rawCross := e.do(e.owner, "POST", "/api/assets/"+c1+"/review", map[string]any{
		"verdict": "approved", "target_session": e.dev3,
	}, nil, 400)
	if !strings.Contains(string(rawCross), "不属于素材所在项目") {
		t.Fatalf("跨项目目标应返回明确错误：%s", rawCross)
	}
	if got, _ := e.st.GetAsset(e.ctx, c1); got.Status != store.AssetPending {
		t.Fatalf("跨项目 target_session 被拒后素材状态不应改变：%s", got.Status)
	}
	if len(e.reviewMsgs(e.dev3)) != 0 {
		t.Fatalf("跨项目 target_session 被拒后不应送达消息：%d", len(e.reviewMsgs(e.dev3)))
	}

	// 5. no_notify + create_requirement：不送达会话，记录 sent_as=none，顺手建需求草稿 R-x
	beforeDev1 := len(e.reviewMsgs(e.dev1))
	beforePM := len(e.reviewMsgs(e.pm))
	var out5 struct {
		Asset           store.AssetDetail `json:"asset"`
		Review          store.AssetReview `json:"review"`
		RequirementCode string            `json:"requirement_code"`
	}
	e.do(e.owner, "POST", "/api/assets/"+c1+"/review", map[string]any{
		"verdict":            "rework",
		"comment":            "整体调暗 20%",
		"no_notify":          true,
		"create_requirement": true,
	}, &out5, 200)
	if out5.Review.SentTo != "" || out5.Review.SentAs != store.SentToNone {
		t.Fatalf("no_notify 应记为 none 且不送达：%+v", out5.Review)
	}
	if len(e.reviewMsgs(e.dev1)) != beforeDev1 || len(e.reviewMsgs(e.pm)) != beforePM {
		t.Fatal("no_notify 不应发送任何会话消息")
	}
	if out5.RequirementCode == "" {
		t.Fatal("create_requirement 应返回新建需求编号 R-x")
	}
	req, err := e.st.GetRequirement(e.ctx, out5.RequirementCode)
	if err != nil || req.Status != store.ReqDraft || req.ProjectID != "p1" || !strings.Contains(req.Title, c1) || !strings.Contains(req.Detail, "整体调暗 20%") {
		t.Fatalf("新建的需求草稿不对：%+v %v", req, err)
	}
}

// R-700：批量审核支持 wip 直接标为待审 / 返工，支持指定 target_session、no_notify、create_requirement 与失联提交者回退主调度。
func TestAssetBatchR700(t *testing.T) {
	e := newShareEnv(t)
	e.pushFixture()
	if _, err := e.st.DB().Exec(`UPDATE sessions SET project_id = 'p1' WHERE key IN (?, ?)`, e.pm, e.dev2); err != nil {
		t.Fatal(err)
	}
	png := e.assetFile("bw.png", "image/png", append(append([]byte{}, pngHead...), 'y'))
	r, err := e.st.PushAssets(e.ctx, store.NewAssetPush{
		ProjectID: "p1", Batch: "BW", Status: store.AssetWIP,
		Submitter: store.AssetSubmitter{Kind: store.SubmitterSession, Ref: e.dev1, Name: "分享后端"},
		Items: []protocol.AssetItem{
			{Key: "bw1", Kind: protocol.AssetImage, Category: "概念图", File: &png},
			{Key: "bw2", Kind: protocol.AssetImage, Category: "概念图", File: &png},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	codes := []string{r.Items[0].Code, r.Items[1].Code}

	// 1. 批量标为待审：不发会话消息
	var outPending AssetBatchOut
	e.do(e.owner, "POST", "/api/asset-batches", map[string]any{"assets": codes, "verdict": "pending"}, &outPending, 200)
	if outPending.Count != 2 || outPending.Messages != 0 {
		t.Fatalf("批量标为待审：%+v", outPending)
	}

	// 2. 提交者 dev1 失联，批量返工不指定目标 → 自动回退到在线主调度 pm
	if _, err := e.st.DB().Exec(`UPDATE sessions SET state = ? WHERE key = ?`, store.StateLost, e.dev1); err != nil {
		t.Fatal(err)
	}
	var outPM AssetBatchOut
	e.do(e.owner, "POST", "/api/asset-batches", map[string]any{"assets": codes, "verdict": "rework", "comment": "统一提亮"}, &outPM, 200)
	if outPM.Count != 2 || outPM.Messages != 1 {
		t.Fatalf("回退主调度应合并送出 1 条：%+v", outPM)
	}
	if msgs := e.reviewMsgs(e.pm); len(msgs) != 1 || !strings.Contains(msgs[0].Answer, "统一提亮") || !strings.Contains(msgs[0].Answer, "已结束或失联") || strings.Contains(msgs[0].Answer, "不在线") {
		t.Fatalf("主调度应收到合并返工消息且使用标准状态表述：%+v", msgs)
	}

	// 2b. 单项目批量审核指定跨项目活跃 target_session 应返回 400 并拒绝修改（R-702）
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := e.st.DB().Exec(`INSERT OR IGNORE INTO projects(id, name, created_at) VALUES('p2', 'other-proj', ?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE sessions SET state = 'idle', project_id = 'p2' WHERE key = ?`, e.dev3); err != nil {
		t.Fatal(err)
	}
	_, rawBatchCross := e.do(e.owner, "POST", "/api/asset-batches", map[string]any{
		"assets": codes, "verdict": "approved", "target_session": e.dev3,
	}, nil, 400)
	if !strings.Contains(string(rawBatchCross), "不属于素材所在项目") {
		t.Fatalf("单项目批量跨项目 target_session 应返回明确错误：%s", rawBatchCross)
	}
	if got, _ := e.st.GetAsset(e.ctx, codes[0]); got.Status != store.AssetRework {
		t.Fatalf("批量跨项目 target_session 被拒后状态不应改变：%s", got.Status)
	}
	if len(e.reviewMsgs(e.dev3)) != 0 {
		t.Fatalf("批量跨项目 target_session 被拒后不应送达消息：%d", len(e.reviewMsgs(e.dev3)))
	}

	// 2c. 单项目批量审核指定同项目活跃 target_session（dev2）正常合并送达
	var outManual AssetBatchOut
	e.do(e.owner, "POST", "/api/asset-batches", map[string]any{
		"assets": codes, "verdict": "approved", "target_session": e.dev2,
	}, &outManual, 200)
	if outManual.Count != 2 || outManual.Messages != 1 {
		t.Fatalf("同项目批量指定目标应合并送出 1 条：%+v", outManual)
	}
	if msgs := e.reviewMsgs(e.dev2); len(msgs) != 1 {
		t.Fatalf("dev2 应收到 1 条合并消息：%+v", msgs)
	}

	// 3. 批量返工（从 approved 改判）指定 no_notify + create_requirement
	var outDraft AssetBatchOut
	e.do(e.owner, "POST", "/api/asset-batches", map[string]any{
		"assets": codes, "verdict": "rework", "comment": "批量离线返工意见", "no_notify": true, "create_requirement": true,
	}, &outDraft, 200)
	if outDraft.Count != 2 || outDraft.Messages != 0 || outDraft.RequirementCode == "" {
		t.Fatalf("批量 no_notify + 建草稿：%+v", outDraft)
	}
	req, err := e.st.GetRequirement(e.ctx, outDraft.RequirementCode)
	if err != nil || req.Status != store.ReqDraft || !strings.Contains(req.Title, "等 2 个") || strings.Contains(req.Title, "件") || !strings.Contains(req.Detail, codes[0]) || !strings.Contains(req.Detail, codes[1]) || !strings.Contains(req.Detail, "批量离线返工意见") {
		t.Fatalf("批量新建需求草稿不对：%+v %v", req, err)
	}
	// 验证 no_notify 批量通过不发消息
	var outApprove AssetBatchOut
	e.do(e.owner, "POST", "/api/asset-batches", map[string]any{"assets": codes, "verdict": "approved", "no_notify": true}, &outApprove, 200)
	if outApprove.Count != 2 || outApprove.Messages != 0 {
		t.Fatalf("no_notify 批量通过应发 0 条：%+v", outApprove)
	}
}
