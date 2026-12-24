package jobs

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/j9kkk/dotamoment/internal/auth"
)

func TestPhase1P0_BannedUserBlockedOnCreateJobAndBatch(t *testing.T) {
	env := newPhase3TestEnv(t, nil, nil)
	seedFakeDem(t, env.store, 9801)

	client := newJarClient(t)
	userID := devLogin(t, client, env.ts.URL, "banned_creator", "user", 500)

	// 直接在库里将用户置为 banned（保留会话行，模拟 GetSessionUser 返回 ErrUserBanned）
	if _, err := env.store.DB().Exec(`UPDATE users SET status = ? WHERE id = ?`, auth.StatusBanned, userID); err != nil {
		t.Fatalf("ban user in db: %v", err)
	}

	// 同时测 Bearer Token 与 Cookie 两种通道
	tok, _, _, err := env.authStore.CreateSession(userID, auth.ClientTypeMiniprogram, "mp", "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// 1. Cookie 通道请求 POST /api/jobs -> 403 USER_BANNED 且清除 dm_session、不签发 dm_guest
	respJob, bodyJob := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    9801,
		"steam32_id":  123456,
		"template_id": "esports-clean-16x9",
	})
	if respJob.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on POST /api/jobs for banned cookie user, got %d body=%v", respJob.StatusCode, bodyJob)
	}
	if bodyJob["code"] != auth.AuthErrorUserBanned || bodyJob["error"] != "账号已被封禁，无法继续操作" {
		t.Fatalf("unexpected banned POST /api/jobs response: %v", bodyJob)
	}
	clearedSession := false
	for _, c := range respJob.Cookies() {
		if c.Name == auth.SessionCookieName && c.MaxAge < 0 {
			clearedSession = true
		}
		if c.Name == auth.GuestCookieName {
			t.Fatalf("banned user must not be issued dm_guest cookie")
		}
	}
	if !clearedSession {
		t.Fatalf("expected dm_session cookie to be cleared on banned POST /api/jobs")
	}

	// 2. Bearer 通道请求 POST /api/jobs -> 403 USER_BANNED
	bearerReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/jobs", strings.NewReader(`{"match_id":9801,"steam32_id":123456,"template_id":"esports-clean-16x9"}`))
	bearerReq.Header.Set("Content-Type", "application/json")
	bearerReq.Header.Set("Authorization", "Bearer "+tok)
	bearerResp, err := http.DefaultClient.Do(bearerReq)
	if err != nil {
		t.Fatalf("bearer POST /api/jobs failed: %v", err)
	}
	var bearerBody map[string]any
	_ = json.NewDecoder(bearerResp.Body).Decode(&bearerBody)
	bearerResp.Body.Close()
	if bearerResp.StatusCode != http.StatusForbidden || bearerBody["code"] != auth.AuthErrorUserBanned {
		t.Fatalf("expected 403 USER_BANNED on bearer POST /api/jobs, got %d %v", bearerResp.StatusCode, bearerBody)
	}

	// 3. Bearer 通道请求 POST /api/jobs/batch -> 403 USER_BANNED
	batchReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/api/jobs/batch", strings.NewReader(`{"match_id":9801,"steam32_id":123456,"template_ids":["esports-clean-16x9","douyin-headline-9x16"]}`))
	batchReq.Header.Set("Content-Type", "application/json")
	batchReq.Header.Set("Authorization", "Bearer "+tok)
	batchResp, err := http.DefaultClient.Do(batchReq)
	if err != nil {
		t.Fatalf("bearer POST /api/jobs/batch failed: %v", err)
	}
	var batchBody map[string]any
	_ = json.NewDecoder(batchResp.Body).Decode(&batchBody)
	batchResp.Body.Close()
	if batchResp.StatusCode != http.StatusForbidden || batchBody["code"] != auth.AuthErrorUserBanned || batchBody["error"] != "账号已被封禁，无法继续操作" {
		t.Fatalf("expected 403 USER_BANNED on bearer POST /api/jobs/batch, got %d %v", batchResp.StatusCode, batchBody)
	}

	// 确认未创建任何任务
	jobsList, err := env.store.List(10)
	if err != nil {
		t.Fatalf("List jobs: %v", err)
	}
	if len(jobsList) != 0 {
		t.Fatalf("expected 0 jobs created for banned user, got %d", len(jobsList))
	}
}

func TestPhase1P0_PublishKitShareURLIncludesAuthorRef(t *testing.T) {
	env := newPhase4TestEnv(t, true, nil, nil, nil)
	seedFakeDem(t, env.store, 9802)

	owner := newJarClient(t)
	visitor := newJarClient(t)
	ownerUID := devLogin(t, owner, env.ts.URL, "ref_owner", "user", 100)
	devLogin(t, visitor, env.ts.URL, "ref_visitor", "user", 0)

	ownerUser, err := env.authStore.GetUserByID(ownerUID)
	if err != nil || strings.TrimSpace(ownerUser.ReferralCode) == "" {
		t.Fatalf("expected non-empty owner referral_code, user=%+v err=%v", ownerUser, err)
	}

	// 创建并完成一条属于 owner 的任务
	createResp, createBody := doClientJSON(t, owner, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    9802,
		"steam32_id":  44001,
		"template_id": "esports-clean-16x9",
	})
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("create job failed: %d %v", createResp.StatusCode, createBody)
	}
	jobID := createBody["job_id"].(string)
	shareTok := createBody["share_token"].(string)
	waitForJobStatus(t, env.store, jobID, StatusReadyToRender)
	if _, err := env.store.ClaimNextWithWorkerID("w1"); err != nil {
		t.Fatalf("claim job: %v", err)
	}
	if err := env.store.FinishWithMedia(jobID, "w1", StatusDone, "", "outputs/"+jobID+".mp4", ""); err != nil {
		t.Fatalf("finish job: %v", err)
	}

	// 1. 作者自己查询 publish-kit -> share_url 带 ?t=<tok>&ref=<owner_referral_code>
	kitResp, kitBody := doClientJSON(t, owner, env.ts.URL, http.MethodGet, "/api/jobs/"+jobID+"/publish-kit", nil)
	if kitResp.StatusCode != http.StatusOK {
		t.Fatalf("owner publish-kit failed: %d %v", kitResp.StatusCode, kitBody)
	}
	shareURLStr, _ := kitBody["share_url"].(string)
	parsedOwnerURL, err := url.Parse(shareURLStr)
	if err != nil {
		t.Fatalf("invalid share_url %q: %v", shareURLStr, err)
	}
	if parsedOwnerURL.Query().Get("t") != shareTok || parsedOwnerURL.Query().Get("ref") != ownerUser.ReferralCode {
		t.Fatalf("expected share_url to carry t=%q & ref=%q, got %q", shareTok, ownerUser.ReferralCode, shareURLStr)
	}

	// 2. 外部访客通过 share_token 查询 publish-kit -> 同样携带作者的 referral_code（而非访客自己的）
	visResp, visBody := doClientJSON(t, visitor, env.ts.URL, http.MethodGet, "/api/jobs/"+jobID+"/publish-kit?t="+url.QueryEscape(shareTok), nil)
	if visResp.StatusCode != http.StatusOK {
		t.Fatalf("visitor publish-kit failed: %d %v", visResp.StatusCode, visBody)
	}
	visShareURLStr, _ := visBody["share_url"].(string)
	parsedVisURL, err := url.Parse(visShareURLStr)
	if err != nil {
		t.Fatalf("invalid visitor share_url %q: %v", visShareURLStr, err)
	}
	if parsedVisURL.Query().Get("t") != shareTok || parsedVisURL.Query().Get("ref") != ownerUser.ReferralCode {
		t.Fatalf("expected visitor publish-kit share_url to carry author ref=%q, got %q", ownerUser.ReferralCode, visShareURLStr)
	}

	// 3. 访客（guest:*）任务不附加 ref
	guest := newJarClient(t)
	gResp, gBody := doClientJSON(t, guest, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    9802,
		"steam32_id":  44002,
		"template_id": "esports-clean-16x9",
	})
	if gResp.StatusCode != http.StatusOK {
		t.Fatalf("guest create job failed: %d %v", gResp.StatusCode, gBody)
	}
	gJobID := gBody["job_id"].(string)
	waitForJobStatus(t, env.store, gJobID, StatusReadyToRender)
	if _, err := env.store.ClaimNextWithWorkerID("w1"); err != nil {
		t.Fatalf("claim guest job: %v", err)
	}
	if err := env.store.FinishWithMedia(gJobID, "w1", StatusDone, "", "outputs/"+gJobID+".mp4", ""); err != nil {
		t.Fatalf("finish guest job: %v", err)
	}
	gKitResp, gKitBody := doClientJSON(t, guest, env.ts.URL, http.MethodGet, "/api/jobs/"+gJobID+"/publish-kit", nil)
	if gKitResp.StatusCode != http.StatusOK {
		t.Fatalf("guest publish-kit failed: %d %v", gKitResp.StatusCode, gKitBody)
	}
	gShareURL, _ := gKitBody["share_url"].(string)
	parsedGuestURL, err := url.Parse(gShareURL)
	if err != nil {
		t.Fatalf("invalid guest share_url %q: %v", gShareURL, err)
	}
	if parsedGuestURL.Query().Get("ref") != "" {
		t.Fatalf("guest job share_url should not contain ref, got %q", gShareURL)
	}
}

func TestPhase1P0_CancelCleansPendingSubscriptionsAndBlocksResubscribe(t *testing.T) {
	env := newPhase3TestEnv(t, nil, nil)
	env.store.SetOnJobCancelled(func(jobID string) error {
		_, err := env.notifyStore.DeletePendingByJob(jobID)
		return err
	})
	seedFakeDem(t, env.store, 9803)

	client := newJarClient(t)
	devLogin(t, client, env.ts.URL, "cancel_sub_user", "user", 100)

	// 1. 创建任务并等待进入 ready_to_render
	createResp, createBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs", map[string]any{
		"match_id":    9803,
		"steam32_id":  55001,
		"template_id": "esports-clean-16x9",
	})
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("create job failed: %d %v", createResp.StatusCode, createBody)
	}
	jobID := createBody["job_id"].(string)
	waitForJobStatus(t, env.store, jobID, StatusReadyToRender)

	// 2. 订阅该任务的完成通知 -> 应写入一条 pending 记录
	subResp, subBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs/"+jobID+"/subscribe", map[string]any{})
	if subResp.StatusCode != http.StatusOK {
		t.Fatalf("subscribe active job failed: %d %v", subResp.StatusCode, subBody)
	}
	pendingBefore, err := env.notifyStore.ListPendingByJob(jobID)
	if err != nil || len(pendingBefore) != 1 {
		t.Fatalf("expected 1 pending subscription before cancel, got %v err=%v", pendingBefore, err)
	}

	// 3. 主动终止任务 -> Cancel 成功后自动清理未发送的 job_subscriptions
	cancelResp, cancelBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs/"+jobID+"/cancel", nil)
	if cancelResp.StatusCode != http.StatusOK || cancelBody["status"] != StatusCancelled {
		t.Fatalf("cancel job failed: %d %v", cancelResp.StatusCode, cancelBody)
	}
	pendingAfter, err := env.notifyStore.ListPendingByJob(jobID)
	if err != nil || len(pendingAfter) != 0 {
		t.Fatalf("expected 0 pending subscriptions after cancel, got %v err=%v", pendingAfter, err)
	}

	// 4. 对已取消的任务再次订阅 -> 409 JOB_ALREADY_TERMINAL
	resubResp, resubBody := doClientJSON(t, client, env.ts.URL, http.MethodPost, "/api/jobs/"+jobID+"/subscribe", map[string]any{})
	if resubResp.StatusCode != http.StatusConflict || resubBody["code"] != "JOB_ALREADY_TERMINAL" {
		t.Fatalf("expected 409 JOB_ALREADY_TERMINAL when subscribing cancelled job, got %d %v", resubResp.StatusCode, resubBody)
	}
}
