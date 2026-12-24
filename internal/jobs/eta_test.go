package jobs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/billing"
)

func TestETACalculator_QueueInfoAndPreSubmitEstimate(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer store.Close()

	srv := NewServer(store, func() []byte { return []byte("<html></html>") })
	srv.Workers.Touch("w-gpu-1", time.Now())

	makeHighlights := func(matchID, steamID int64) *analyzer.Highlights {
		return &analyzer.Highlights{
			MatchID:    matchID,
			Steam32ID:  steamID,
			PlayerSlot: 0,
			HeroName:   "npc_dota_hero_antimage",
			TickRate:   30,
			Clips: []analyzer.Clip{
				{ID: "c1", Type: "triple_kill", Label: "TRIPLE KILL", StartTick: 1000, EndTick: 1900, StartSec: 33, EndSec: 63},
			},
		}
	}

	// Job 1: currently rendering
	j1, err := store.CreateWithOptions("j1", 1001, 100, "cinema-combat-16x9", billing.PriorityCredits, nil)
	if err != nil {
		t.Fatalf("create j1: %v", err)
	}
	if err := store.SetReadyToRender(j1.ID, makeHighlights(1001, 100), "/tmp/1001.dem"); err != nil {
		t.Fatalf("ready j1: %v", err)
	}
	claimed, err := store.ClaimNextWithWorkerID("w-gpu-1")
	if err != nil || claimed == nil || claimed.ID != "j1" {
		t.Fatalf("claim j1: %v %+v", err, claimed)
	}

	// Job 2: VIP ready_to_render (ahead of standard/guest)
	j2, _ := store.CreateWithOptions("j2", 1002, 100, "cinema-combat-16x9", billing.PriorityCreatorSub, nil)
	_ = store.SetReadyToRender(j2.ID, makeHighlights(1002, 100), "/tmp/1002.dem")

	// Job 3: Guest ready_to_render (behind j1 rendering + j2 VIP)
	j3, _ := store.CreateWithOptions("j3", 1003, 100, "combat-rush-9x16", billing.PriorityGuest, nil)
	_ = store.SetReadyToRender(j3.ID, makeHighlights(1003, 100), "/tmp/1003.dem")

	// Job 4: Same match as j2 (should predict master tape reuse!)
	j4, _ := store.CreateWithOptions("j4", 1002, 100, "combat-rush-9x16", billing.PriorityGuest, nil)
	_ = store.SetReadyToRender(j4.ID, makeHighlights(1002, 100), "/tmp/1002.dem")

	list, err := store.List(20)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	srv.populateQueueInfo(list...)

	byID := map[string]*Job{}
	for _, j := range list {
		byID[j.ID] = j
	}

	if byID["j1"].QueueInfo == nil || byID["j1"].QueueInfo.ETAStartSec != 0 || byID["j1"].QueueInfo.ETADoneSec <= 0 {
		t.Fatalf("j1 rendering queue_info unexpected: %+v", byID["j1"].QueueInfo)
	}
	// j2 is queue head, BUT j1 is rendering so ahead_rendering=1, ahead_queued=0, ahead_total=1
	if qi := byID["j2"].QueueInfo; qi == nil || qi.AheadRendering != 1 || qi.AheadQueued != 0 || qi.AheadTotal != 1 || qi.ETAStartSec <= 0 || qi.MayBePreempted {
		t.Fatalf("j2 VIP queue_info unexpected: %+v", qi)
	}
	// j3 is behind j1 (rendering) + j2 (VIP queued)
	if qi := byID["j3"].QueueInfo; qi == nil || qi.AheadRendering != 1 || qi.AheadQueued != 1 || qi.AheadTotal != 2 || !qi.MayBePreempted || qi.ETAStartSec <= byID["j2"].QueueInfo.ETAStartSec {
		t.Fatalf("j3 guest queue_info unexpected: %+v", qi)
	}
	// j4 shares match 1002 with j2, so it should detect IsMasterReuse = true
	if qi := byID["j4"].QueueInfo; qi == nil || !qi.IsMasterReuse {
		t.Fatalf("j4 same-match queue_info should predict master reuse: %+v", qi)
	}

	// Pre-submit estimate for guest vs VIP
	guestEst := srv.EstimateQueueForBilling(billing.PriorityGuest, 9999, 100, "cinema-combat-16x9", false)
	if guestEst == nil || guestEst.AheadTotal != 4 || guestEst.ETAStartSec <= 0 || guestEst.VIPEtaDoneSec <= 0 || guestEst.VIPEtaDoneSec >= guestEst.ETADoneSec {
		t.Fatalf("guest pre-submit estimate unexpected: %+v", guestEst)
	}
	vipEst := srv.EstimateQueueForBilling(billing.PriorityCreatorSub, 9999, 100, "cinema-combat-16x9", false)
	if vipEst == nil || vipEst.AheadTotal != 2 || vipEst.VIPEtaDoneSec != 0 {
		t.Fatalf("vip pre-submit estimate unexpected: %+v", vipEst)
	}

	// GET /api/queue/status endpoint
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/queue/status")
	if err != nil {
		t.Fatalf("GET /api/queue/status: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("queue status code = %d", resp.StatusCode)
	}
	var qResp billing.QueueEstimate
	if err := json.NewDecoder(resp.Body).Decode(&qResp); err != nil {
		t.Fatalf("decode queue status: %v", err)
	}
	if qResp.RenderingCount != 1 || qResp.QueueDepth != 3 || !qResp.WorkerOnline {
		t.Fatalf("queue status payload unexpected: %+v", qResp)
	}
}

func TestPreviewStatusEndpointAndWorkerOffline(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer store.Close()

	srv := NewServer(store, func() []byte { return []byte("<html></html>") })
	// Simulate worker seen long ago -> offline alert!
	srv.Workers.Touch("w-old", time.Now().Add(-10*time.Minute))

	est := srv.EstimateQueueForBilling(billing.PriorityGuest, 1001, 100, "cinema-combat-16x9", false)
	if est == nil || est.WorkerOnline || est.LoadLevel != "offline" {
		t.Fatalf("expected offline estimate, got %+v", est)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Preview status when idle
	resp, err := http.Get(ts.URL + "/api/matches/999001/preview/status?steam32_id=12345")
	if err != nil {
		t.Fatalf("GET preview/status: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview/status code = %d", resp.StatusCode)
	}
	var st PreviewStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("decode preview/status: %v", err)
	}
	if st.State != "idle" {
		t.Fatalf("expected idle state, got %+v", st)
	}

	// Preview status when cached
	now := time.Now()
	_ = store.UpsertPreview(999001, 12345, &analyzer.Highlights{
		MatchID: 999001, Steam32ID: 12345, HeroName: "npc_dota_hero_pudge",
	}, "/tmp/999001.dem", now, now.Add(time.Hour))

	resp2, err := http.Get(ts.URL + "/api/matches/999001/preview/status?steam32_id=12345")
	if err != nil {
		t.Fatalf("GET preview/status cached: %v", err)
	}
	defer resp2.Body.Close()
	var st2 PreviewStatusResponse
	_ = json.NewDecoder(resp2.Body).Decode(&st2)
	if st2.State != "cached" || st2.Progress != 100 {
		t.Fatalf("expected cached state, got %+v", st2)
	}
}
