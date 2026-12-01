// Package desktopbootstrap binds the integrated NexoDesk desktop client using
// the owner's password without exposing registration or device tokens to UI.
package desktopbootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"nexodesk/internal/agent"
)

const DefaultServer = "https://desk.mclary.site"

type Config struct {
	Server  string
	DataDir string
	Dev     bool
}

type Request struct {
	Password   string `json:"password"`
	Name       string `json:"name"`
	RustDeskID string `json:"rustdesk_id"`
}

type Result struct {
	DeviceID string `json:"device_id"`
	Status   string `json:"status"`
}

type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func PublicError(err error) *Error {
	var public *Error
	if errors.As(err, &public) {
		return public
	}
	switch {
	case errors.Is(err, agent.ErrBindingRejected):
		return &Error{"rebind_required", "设备凭证已失效或已被撤销，请在账户中核对绑定；本机身份和操作记录保持不变。"}
	case errors.Is(err, agent.ErrServerUpgradeRequired):
		return &Error{"server_upgrade_required", "管理服务需要升级后才能验证此设备；本机身份保持不变。"}
	case errors.Is(err, agent.ErrOriginMismatch):
		return &Error{"origin_mismatch", "此设备已绑定另一台服务器，不能覆盖现有身份。"}
	case errors.Is(err, agent.ErrBindingState):
		return &Error{"local_state_error", "本机绑定记录无法读取，请检查数据目录权限与完整性；不会自动覆盖记录。"}
	case errors.Is(err, agent.ErrBindingPersistence):
		return &Error{"local_state_error", "注册凭证未能安全保存，本次绑定未完成；请在账户中核对并撤销可能创建的设备后重试。"}
	case errors.Is(err, agent.ErrNotEnrolled):
		return &Error{"not_enrolled", "此设备尚未绑定，请先在 NexoDesk 中登录。"}
	default:
		return &Error{"operation_failed", "操作未完成，请检查本地权限、网络连接和管理服务状态。"}
	}
}

func ResolveConfig(config Config) (Config, error) {
	if config.Server == "" {
		config.Server = DefaultServer
	}
	server, err := agent.NormalizeServer(config.Server, config.Dev)
	if err != nil {
		return Config{}, &Error{"invalid_config", "管理服务器必须使用 HTTPS；开发模式仅允许本机环回 HTTP。"}
	}
	config.Server = server
	if config.DataDir == "" {
		root, err := os.UserConfigDir()
		if err != nil {
			return Config{}, &Error{"invalid_config", "无法定位当前用户的数据目录。"}
		}
		config.DataDir = filepath.Join(root, "NexoDesk", "agent")
	}
	return config, nil
}

func (c Config) AgentConfig() agent.Config {
	return agent.Config{Server: c.Server, DataDir: c.DataDir, Dev: c.Dev}
}

var rustDeskIDPattern = regexp.MustCompile(`^[0-9]{6,16}$`)

func EngineIDReady(id string) bool { return rustDeskIDPattern.MatchString(id) }

// Run reuses a verified identity, or logs in for a one-time enrollment. Passwords
// and owner sessions are neither persisted nor returned to the desktop UI.
func Run(ctx context.Context, config Config, request Request) (Result, error) {
	config, err := ResolveConfig(config)
	if err != nil {
		return Result{}, err
	}
	info, err := agent.InspectBinding(config.AgentConfig())
	if err != nil {
		return Result{}, PublicError(err)
	}
	if info.Enrolled {
		return reuse(ctx, config)
	}
	if len(request.Password) < 16 || len(request.Password) > 72 || len(request.Name) > 120 || !EngineIDReady(request.RustDeskID) {
		return Result{}, &Error{"invalid_request", "请输入管理员密码，并等待本机远程控制 ID 就绪。"}
	}
	agentConfig := config.AgentConfig()
	agentConfig.Name, agentConfig.RustDeskID = request.Name, request.RustDeskID
	a, err := agent.New(agentConfig)
	if err != nil {
		return Result{}, &Error{"local_state_error", "无法独占打开设备数据目录，请先结束重复的绑定进程并检查权限。"}
	}
	defer a.Close()
	// Another bootstrap may have completed between the read-only check and lock.
	if a.BindingStatus().Enrolled {
		return reuse(ctx, config)
	}
	owner, err := newOwnerClient(config.Server)
	if err != nil {
		return Result{}, &Error{"connection_failed", "无法初始化安全登录连接。"}
	}
	var login struct {
		CSRF string `json:"csrf_token"`
	}
	if err := owner.post(ctx, "/api/v1/auth/login", map[string]string{"password": request.Password}, &login, ""); err != nil {
		return Result{}, loginError(err)
	}
	if len(login.CSRF) < 16 || len(login.CSRF) > 128 {
		return Result{}, &Error{"invalid_response", "登录响应缺少有效的安全校验信息。"}
	}
	defer owner.logout(login.CSRF)
	var enrollment struct {
		Token string `json:"token"`
	}
	if err := owner.post(ctx, "/api/v1/enrollment-tokens", struct{}{}, &enrollment, login.CSRF); err != nil {
		return Result{}, &Error{"enrollment_failed", "无法为此设备申请一次性绑定许可，请稍后重试。"}
	}
	if len(enrollment.Token) != 43 {
		return Result{}, &Error{"invalid_response", "服务端返回了无效的绑定许可。"}
	}
	if err := a.EnrollWithToken(ctx, enrollment.Token); err != nil {
		if errors.Is(err, agent.ErrBindingPersistence) {
			return Result{}, PublicError(err)
		}
		return Result{}, &Error{"enrollment_failed", "设备注册未完成，请检查网络并在账户中核对是否已创建该设备。"}
	}
	return Result{DeviceID: a.BindingStatus().DeviceID, Status: "enrolled"}, nil
}

func reuse(ctx context.Context, config Config) (Result, error) {
	info, err := agent.CheckBinding(ctx, config.AgentConfig())
	if err != nil {
		return Result{}, PublicError(err)
	}
	return Result{DeviceID: info.DeviceID, Status: "reused"}, nil
}

type ownerClient struct {
	server string
	http   *http.Client
}

type responseStatus int

func (s responseStatus) Error() string { return http.StatusText(int(s)) }

func newOwnerClient(server string) (*ownerClient, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	return &ownerClient{server: server, http: &http.Client{Jar: jar, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("owner authentication redirects are forbidden")
	}}}, nil
}

func (c *ownerClient) post(ctx context.Context, path string, body, result any, csrf string) error {
	data, err := json.Marshal(body)
	if err != nil {
		return errors.New("invalid owner request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.server+path, bytes.NewReader(data))
	if err != nil {
		return errors.New("cannot create owner request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", c.server)
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	response, err := c.http.Do(req)
	if err != nil {
		return errors.New("secure owner connection failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return responseStatus(response.StatusCode)
	}
	data, err = io.ReadAll(io.LimitReader(response.Body, (64<<10)+1))
	if err != nil || len(data) > 64<<10 {
		return errors.New("invalid owner response size")
	}
	if result != nil && json.Unmarshal(data, result) != nil {
		return errors.New("invalid owner response")
	}
	return nil
}

func (c *ownerClient) logout(csrf string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = c.post(ctx, "/api/v1/auth/logout", struct{}{}, nil, csrf)
	// The jar is scoped to this bootstrap only; no owner cookie survives it.
	c.http.Jar = nil
	c.http.CloseIdleConnections()
}

func loginError(err error) *Error {
	var status responseStatus
	if errors.As(err, &status) {
		switch status {
		case http.StatusUnauthorized:
			return &Error{"authentication_failed", "管理员密码不正确。"}
		case http.StatusTooManyRequests, http.StatusServiceUnavailable:
			return &Error{"try_again_later", "登录尝试过多或验证繁忙，请稍后重试。"}
		case http.StatusNotFound:
			return &Error{"server_upgrade_required", "管理服务未提供所需登录接口，请先检查服务版本。"}
		}
	}
	return &Error{"connection_failed", "无法安全登录管理服务，请检查域名、网络和 HTTPS 证书。"}
}
