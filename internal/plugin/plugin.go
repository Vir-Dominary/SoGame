package plugin

const (
	StateIdle        = "idle"
	StateReady       = "ready"
	StateActive      = "active"
	StateError       = "error"
	StateUnsupported = "unsupported"

	// 标准操作 ID，大多数插件都会用到
	ActionActivate   = "activate"
	ActionDeactivate = "deactivate"
)

// Plugin 是利用虚拟网络会话的游戏或工具扩展。
//
// 每个插件在 ExecuteAction 中自行处理自己的操作。两个标准操作为
// "activate" 和 "deactivate"，插件也可以定义额外的自定义 action ID
// （例如 "start-server"、"configure" 等）。
type Plugin interface {
	Meta() Meta
	Ready() bool
	CanActivate(session Session) (bool, string)
	Status(session Session) Status
	ExecuteAction(actionID string, session Session) error
}

// AutoInjector 是插件的可选自动执行能力（类型断言接入，不实现则为纯手动插件）。
//
// 宿主（前端轮询）在用户已授权（config.PluginAutoConsent[pluginID]=true）
// 且 AutoTrigger 返回 true 时，自动执行标准 activate 动作——与手动按钮
// 走完全相同的 ExecuteAction 路径（幂等/哨兵/状态上报全部复用）。
//
// 红线：AutoTrigger 必须自行包含"当前未在执行中"的互斥判定（Wails 每个
// 调用独立 goroutine，宿主不做串行化），且只读不副作用——真正的执行
// 语义全部留在 ExecuteAction。
type AutoInjector interface {
	AutoTrigger(session Session) (shouldAuto bool, reason string)
}

type Meta struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	Game          string `json:"game"`
	RuntimeDir    string `json:"runtime_dir"`
	RequiresAdmin bool   `json:"requires_admin"`
}

type Status struct {
	State   string            `json:"state"`
	Message string            `json:"message"`
	Details map[string]string `json:"details"`
	Actions []Action          `json:"actions"`
}

type Action struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
}
