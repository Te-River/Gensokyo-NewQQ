package webui

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/mylog"
)

// security.go — WebUI 认证面加固：cookie 属性、CSRF、同源校验、请求体上限与注销端点。
// 所有拒绝分支沿用既有 {"error":...} 形状；新会话类端点仍用 {"code","message"}。

const (
	loginCookieName  = "login_cookie"
	csrfCookieName   = "csrf_token"
	csrfHeaderName   = "X-CSRF-Token"
	authCookieMaxAge = ExpirationHours * 3600
	// maxAPIBodyBytes 是 /webui/api/* 请求体上限（1 MiB）。
	maxAPIBodyBytes = 1 << 20
)

// isSecureRequest 判定请求是否出自 HTTPS：直连 TLS 或反向代理声明 X-Forwarded-Proto: https。
func isSecureRequest(c *gin.Context) bool {
	return c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
}

// setAuthCookie 写入登录/CSRF cookie：Path=/、SameSite=Lax、MaxAge 24h，Secure 随请求协议。
func setAuthCookie(c *gin.Context, name, value string, httpOnly bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   authCookieMaxAge,
		HttpOnly: httpOnly,
		Secure:   isSecureRequest(c),
		SameSite: http.SameSiteLaxMode,
	})
}

// clearAuthCookie 让浏览器立即丢弃指定 cookie（Max-Age=-1）。
func clearAuthCookie(c *gin.Context, name string, httpOnly bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: httpOnly,
		Secure:   isSecureRequest(c),
		SameSite: http.SameSiteLaxMode,
	})
}

// generateCSRFToken 生成 32 字节随机数的 hex 串（64 字符）。
func generateCSRFToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate csrf token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// issueCSRFCookie 生成并写入新的 csrf_token cookie（非 HttpOnly，供前端 JS 读取后回传请求头）。
func issueCSRFCookie(c *gin.Context) error {
	token, err := generateCSRFToken()
	if err != nil {
		return err
	}
	setAuthCookie(c, csrfCookieName, token, false)
	return nil
}

// ensureCSRFCookie 在请求未携带 csrf_token cookie 时补发一个（存量登录态首次 check-login-status）。
func ensureCSRFCookie(c *gin.Context) error {
	if v, err := c.Cookie(csrfCookieName); err == nil && v != "" {
		return nil
	}
	return issueCSRFCookie(c)
}

// csrfMatched 校验 X-CSRF-Token 请求头与 csrf_token cookie 常量时间相等。
func csrfMatched(c *gin.Context) bool {
	cookieToken, err := c.Cookie(csrfCookieName)
	if err != nil || cookieToken == "" {
		return false
	}
	headerToken := c.GetHeader(csrfHeaderName)
	if headerToken == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookieToken), []byte(headerToken)) == 1
}

// isSameOrigin 判定 Origin 头与请求 Host 是否同源（含端口一致，缺省端口按协议补全）。
func isSameOrigin(origin, requestHost string, secure bool) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	originHost := strings.ToLower(u.Hostname())
	originPort := u.Port()
	if originPort == "" {
		if u.Scheme == "https" {
			originPort = "443"
		} else {
			originPort = "80"
		}
	}
	reqHost, reqPort, err := net.SplitHostPort(requestHost)
	if err != nil {
		reqHost = requestHost
		if secure {
			reqPort = "443"
		} else {
			reqPort = "80"
		}
	}
	return strings.EqualFold(originHost, reqHost) && originPort == reqPort
}

// originAllowed 对带 Origin 头的请求做同源校验；无 Origin（非浏览器客户端）放行。
// 反向代理改写 Host（Nginx 默认 proxy_set_header Host $proxy_host）时，若请求来自
// 本机回环代理（RemoteIP 为 127.0.0.1/::1），额外接受 X-Forwarded-Host（取第一个值）；
// 非回环来源不信任任何转发头，避免用伪造 X-Forwarded-Host 绕过。
func originAllowed(c *gin.Context) bool {
	origin := c.GetHeader("Origin")
	if origin == "" {
		return true
	}
	secure := isSecureRequest(c)
	if isSameOrigin(origin, c.Request.Host, secure) {
		return true
	}
	if isLoopbackIP(c.RemoteIP()) {
		xfHost := strings.TrimSpace(strings.SplitN(c.GetHeader("X-Forwarded-Host"), ",", 2)[0])
		if xfHost != "" {
			return isSameOrigin(origin, xfHost, secure)
		}
	}
	return false
}

// isLoopbackIP 报告 ipStr 是否为回环地址（127.0.0.0/8 或 ::1）。
func isLoopbackIP(ipStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	return ip != nil && ip.IsLoopback()
}

// isSafeMethod 报告 HTTP 方法是否为幂等方法（无需 CSRF）。
func isSafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return false
}

// isBodyTooLarge 报告 JSON 绑定错误是否来自 MaxBytesReader 超限（→ 413）。
func isBodyTooLarge(err error) bool {
	var mbe *http.MaxBytesError
	return errors.As(err, &mbe)
}

// webuiAPIGuard 是 /webui/api/* 的统一前置守卫（已响应并 Abort 时返回 false）：
// 请求体上限 → 同源校验 → Cookie 鉴权 → CSRF（login POST 豁免）。
func webuiAPIGuard(c *gin.Context) bool {
	if c.Request.ContentLength > maxAPIBodyBytes {
		c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
		return false
	}
	if c.Request.Body != nil {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxAPIBodyBytes)
	}

	fp := c.Param("filepath")
	isLoginPath := fp == "/api/login" && c.Request.Method == http.MethodPost
	isCheckLoginPath := fp == "/api/check-login-status" && c.Request.Method == http.MethodGet

	// 同源校验先于鉴权：跨源请求（含日志 WS 升级）一律 403
	if !originAllowed(c) {
		if strings.EqualFold(c.GetHeader("Upgrade"), "websocket") {
			Audit(c.ClientIP(), "ws_upgrade_denied", fp, "origin mismatch")
			mylog.Printf("webui: websocket upgrade denied ip=%s path=%s", c.ClientIP(), fp)
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "origin mismatch"})
		return false
	}

	if !isLoginPath && !isCheckLoginPath {
		cookieValue, err := c.Cookie(loginCookieName)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Missing authentication cookie"})
			return false
		}
		isValid, err := ValidateCookie(cookieValue)
		if err != nil || !isValid {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Invalid or expired cookie"})
			return false
		}
	}

	if !isLoginPath && !isSafeMethod(c.Request.Method) && !csrfMatched(c) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "csrf token mismatch"})
		return false
	}
	return true
}

// HandleLogoutRequest POST /webui/api/logout — 注销当前会话：撤销 bbolt 中的 cookie 并清 Set-Cookie。
func HandleLogoutRequest(c *gin.Context) {
	cookieValue, err := c.Cookie(loginCookieName)
	if err != nil {
		writeJSONError(c, http.StatusUnauthorized, "missing authentication cookie")
		return
	}
	if err := RevokeCookie(cookieValue); err != nil {
		mylog.Printf("webui: revoke cookie failed: %v", err)
		writeJSONError(c, http.StatusInternalServerError, "failed to revoke session")
		return
	}
	clearAuthCookie(c, loginCookieName, true)
	Audit(c.ClientIP(), "logout", "", "ok")
	c.Status(http.StatusNoContent)
}

// HandleRevokeAllSessions POST /webui/api/sessions/revoke-all — 撤销全部登录 cookie 并轮换 CSRF token。
func HandleRevokeAllSessions(c *gin.Context) {
	revoked, err := RevokeAllCookies()
	if err != nil {
		mylog.Printf("webui: revoke all cookies failed: %v", err)
		writeJSONError(c, http.StatusInternalServerError, "failed to revoke sessions")
		return
	}
	if err := issueCSRFCookie(c); err != nil {
		mylog.Printf("webui: rotate csrf token failed: %v", err)
		writeJSONError(c, http.StatusInternalServerError, "failed to rotate csrf token")
		return
	}
	clearAuthCookie(c, loginCookieName, true)
	Audit(c.ClientIP(), "revoke_all", "", "ok")
	active, err := ListActiveCookies()
	if err != nil {
		mylog.Printf("webui: count active cookies failed: %v", err)
	}
	c.JSON(http.StatusOK, gin.H{"revoked": revoked, "active_cookies": active})
}
