package social

import "testing"

// GetActiveGuildCount 在_guildMgr未初始化时(如单元测试进程未走SocialServer.Init)
// 必须返回0而不是panic:该函数每秒被SocialServer的指标刷新调用,
// 初始化完成前的首个心跳窗口内就会执行
func TestGetActiveGuildCountNil(t *testing.T) {
	if _guildMgr != nil {
		t.Skip("guild mgr already initialized in this test process")
	}
	if got := GetActiveGuildCount(); got != 0 {
		t.Fatalf("GetActiveGuildCount with nil mgr = %v, want 0", got)
	}
}
