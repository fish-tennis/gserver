package metrics

import (
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

// 等待运维HTTP服务就绪(Start为异步启动)
func waitServerReady(t *testing.T, addr string) {
	t.Helper()
	for i := 0; i < 100; i++ {
		resp, err := http.Get("http://" + addr + "/metrics")
		if err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("metrics server not ready")
}

func TestMetricsHttpServer(t *testing.T) {
	addr := "127.0.0.1:19399"
	Init("Test", 999)
	SetOnlineCount(3)
	IncPacketReceived()
	// 端口被占用时同步返回错误(调用方可即时告警,不再静默降级)
	blocker, err := net.Listen("tcp", "127.0.0.1:19398")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	if err := Start("127.0.0.1:19398"); err == nil {
		t.Fatal("expected error when port is in use")
	}
	if err := Start(addr); err != nil {
		t.Fatal(err)
	}
	defer Shutdown()
	waitServerReady(t, addr)

	// /metrics 返回自定义指标
	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	for _, name := range []string{
		"online_players",
		"packets_total",
		"goroutines",
		"db_worker_queue_len",
	} {
		if !strings.Contains(text, name) {
			t.Fatalf("metrics response missing %v", name)
		}
	}
	// 标签和值
	if !strings.Contains(text, `server_type="Test"`) || !strings.Contains(text, `server_id="999"`) {
		t.Fatal("metrics response missing server labels")
	}

	// pprof 首页
	pprofResp, err := http.Get("http://" + addr + "/debug/pprof/")
	if err != nil {
		t.Fatal(err)
	}
	defer pprofResp.Body.Close()
	if pprofResp.StatusCode != http.StatusOK {
		t.Fatalf("pprof index status: %v", pprofResp.StatusCode)
	}
	// pprof profile 端点(cpu profile 0秒采样)
	profileResp, err := http.Get("http://" + addr + "/debug/pprof/profile?seconds=1")
	if err != nil {
		t.Fatal(err)
	}
	defer profileResp.Body.Close()
	if profileResp.StatusCode != http.StatusOK {
		t.Fatalf("pprof profile status: %v", profileResp.StatusCode)
	}

	// Shutdown 后可重复 Start(模拟进程重启场景下包内状态复位)
	Shutdown()
	if httpServer != nil {
		t.Fatal("httpServer should be nil after Shutdown")
	}
}

// TestMetricFunctions 验证各指标的Set/Inc函数语义:
// Gauge写入读值、Counter累加、带标签的CounterVec按标签维度独立计数。
// 注:指标是包级单例,本用例是这些新增指标的唯一写入方,直接断言绝对值即可
func TestMetricFunctions(t *testing.T) {
	// Gauge类
	SetActiveGuilds(12)
	if got := testutil.ToFloat64(activeGuilds); got != 12 {
		t.Fatalf("activeGuilds = %v, want 12", got)
	}
	// Counter类
	IncFallback()
	IncFallback()
	if got := testutil.ToFloat64(fallbacks); got != 2 {
		t.Fatalf("fallbacks = %v, want 2", got)
	}
	IncAlert()
	if got := testutil.ToFloat64(alerts); got != 1 {
		t.Fatalf("alerts = %v, want 1", got)
	}
	IncPlayerChannelDrop()
	if got := testutil.ToFloat64(playerChannelDrops); got != 1 {
		t.Fatalf("playerChannelDrops = %v, want 1", got)
	}
	// CounterVec类:同指标不同标签独立计数(运维查询按标签分组,串扰会导致归因错误)
	IncRouteError("GameServerNotReached")
	IncRouteError("GameServerNotReached")
	IncRouteError("PlayerNil")
	if got := testutil.ToFloat64(routeErrors.WithLabelValues("GameServerNotReached")); got != 2 {
		t.Fatalf("routeErrors[GameServerNotReached] = %v, want 2", got)
	}
	if got := testutil.ToFloat64(routeErrors.WithLabelValues("PlayerNil")); got != 1 {
		t.Fatalf("routeErrors[PlayerNil] = %v, want 1", got)
	}
	IncLoginRequest("ok")
	IncLoginRequest("try_later")
	if got := testutil.ToFloat64(loginRequests.WithLabelValues("ok")); got != 1 {
		t.Fatalf("loginRequests[ok] = %v, want 1", got)
	}
}
