// Package metrics 提供运维监控能力:
//   - Prometheus 指标暴露(/metrics): 在线人数/协程数/消息处理数/DB协程池积压等,
//     并自动附带 go_* / process_* 运行时指标(client_golang默认注册)
//   - pprof 在线性能分析(/debug/pprof/*)
//
// 两个能力共用同一个HTTP服务,由配置文件的 MetricsAddr 决定是否开启,
// 建议只监听内网地址(如 127.0.0.1:19001),避免暴露到公网
package metrics

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	// 本进程的服务器标签(GaugeVec的标签值),Init时赋值
	serverLabels prometheus.Labels

	onlinePlayers = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "online_players",
		Help: "Current online players (Game: online player count; Gate: bound client connections)",
	}, []string{"server_type", "server_id"})

	goroutines = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "goroutines",
		Help: "Current goroutine count of this process (including one goroutine per player)",
	})

	packetsReceived = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "packets_total",
		Help: "Total packets processed (client and inter-server messages); use rate() for per-second throughput",
	})

	dbWorkerQueueLen = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "db_worker_queue_len",
		Help: "Queued tasks in the DB worker pool (Game/Login only); near the cap (8 workers * 64 queue capacity) indicates DB backlog",
	})

	activeGuilds = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "active_guilds",
		Help: "Current active guild entities on Social servers",
	})

	routeErrors = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "route_errors_total",
		Help: "Total gate routing failures by reason (GameServerNotReached/PlayerNil/...)",
	}, []string{"reason"})

	fallbacks = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "fallbacks_total",
		Help: "Total gate fallback migrations to another game server (heartbeat timeout)",
	})

	loginRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "login_requests_total",
		Help: "Total login requests by result (ok/not_reg/try_later/error)",
	}, []string{"result"})

	alerts = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "alerts_total",
		Help: "Total alerts sent via webhook",
	})

	playerChannelDrops = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "player_channel_drops_total",
		Help: "Total client messages dropped due to full player channel (player coroutine backlog)",
	})

	// 运维HTTP服务(nil=未启动)
	httpServer *http.Server
)

func init() {
	prometheus.MustRegister(onlinePlayers, goroutines, packetsReceived, dbWorkerQueueLen,
		activeGuilds, routeErrors, fallbacks, loginRequests, alerts, playerChannelDrops)
}

// Init 设置进程的服务器标签,在BaseServer.Init中调用(先于Start)
func Init(serverType string, serverId int32) {
	serverLabels = prometheus.Labels{
		"server_type": serverType,
		"server_id":   strconv.Itoa(int(serverId)),
	}
}

// Start 启动运维HTTP服务:/metrics + /debug/pprof/*
// 同步绑定端口并返回绑定结果:端口冲突等部署错误可被调用方即时感知(告警/日志),
// 避免"配置了监控但实际未生效"的静默降级
func Start(addr string) error {
	if httpServer != nil {
		return nil
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	// 手动注册pprof handler到独立的mux,避免污染http.DefaultServeMux
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	httpServer = &http.Server{Addr: addr, Handler: mux}
	go func() {
		slog.Info("metrics server start", "addr", addr)
		// NOTE: 不写 httpServer=nil——避免与 Shutdown(Exit协程)对该包变量构成数据竞争;
		// 绑定失败已在上方同步返回,Serve 的意外退出仅记录日志,进程内无重试Start的调用方
		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("metrics server error", "addr", addr, "err", err)
		}
	}()
	return nil
}

// Shutdown 优雅关闭运维HTTP服务
func Shutdown() {
	if httpServer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		slog.Warn("metrics server shutdown err", "err", err)
	}
	httpServer = nil
}

// SetOnlineCount 更新在线人数指标(每秒随心跳更新)
func SetOnlineCount(n int32) {
	if serverLabels == nil {
		return
	}
	onlinePlayers.With(serverLabels).Set(float64(n))
}

// SetGoroutines 更新协程数指标(每秒随心跳更新)
func SetGoroutines(n int) {
	goroutines.Set(float64(n))
}

// SetDbWorkerQueueLen 更新DB协程池排队数指标(每秒随心跳更新)
func SetDbWorkerQueueLen(n int) {
	dbWorkerQueueLen.Set(float64(n))
}

// IncPacketReceived 消息处理计数+1(热路径,单次原子加)
func IncPacketReceived() {
	packetsReceived.Inc()
}

// SetActiveGuilds 更新本服活跃公会实体数指标(Social服每秒更新)
func SetActiveGuilds(n int) {
	activeGuilds.Set(float64(n))
}

// IncRouteError 网关路由失败计数+1,按reason分类(GameServerNotReached/PlayerNil/...)
func IncRouteError(reason string) {
	routeErrors.WithLabelValues(reason).Inc()
}

// IncFallback 网关fallback迁移计数+1(目标game服心跳超时判定死亡,玩家迁移到其他game服)
func IncFallback() {
	fallbacks.Inc()
}

// IncLoginRequest 登录请求计数+1,按result分类(ok/not_reg/try_later/error)
func IncLoginRequest(result string) {
	loginRequests.WithLabelValues(result).Inc()
}

// IncAlert webhook告警发送计数+1
func IncAlert() {
	alerts.Inc()
}

// IncPlayerChannelDrop 玩家协程channel满导致丢弃计数+1(玩家协程严重积压的信号)
func IncPlayerChannelDrop() {
	playerChannelDrops.Inc()
}
