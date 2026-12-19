package server

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Fatpandac/AnyCast/internal/config"
	"github.com/go-webauthn/webauthn/protocol"
)

func random(n int) []byte    { b := make([]byte, n); rand.Read(b); return b }
func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func equal(x, y string) bool { return hmac.Equal([]byte(x), []byte(y)) }
func env(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return fallback
}
func defaultPassword(a config.Admin) bool {
	return a.Hash == "" && (os.Getenv("ANYCAST_ADMIN_PASSWORD") == "" || os.Getenv("ANYCAST_ADMIN_PASSWORD") == "adminadmin")
}
func passwordHash(pass string, salt []byte) string {
	key, err := pbkdf2.Key(sha256.New, pass, salt, 200000, 32)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("pbkdf2_sha256$200000$%x$%x", salt, key)
}
func verifyPassword(a config.Admin, pass string) bool {
	if a.Hash == "" {
		return equal(env("ANYCAST_ADMIN_PASSWORD", "adminadmin"), pass)
	}
	fields := strings.Split(a.Hash, "$")
	if len(fields) != 4 {
		return false
	}
	salt, err := hex.DecodeString(fields[2])
	return err == nil && equal(a.Hash, passwordHash(pass, salt))
}
func forbiddenHost(host string) bool {
	for _, s := range []string{"youtube.com", "youtu.be", "bilibili.com", "b23.tv"} {
		if host == s || strings.HasSuffix(host, "."+s) {
			return true
		}
	}
	return false
}

var originPattern = regexp.MustCompile(`^https://([a-z0-9.-]{1,253})(?::([0-9]{1,5}))?/?$`)
var labelPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func normalize(raw string) (string, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return "", nil
	}
	m := originPattern.FindStringSubmatch(raw)
	bad := fail(422, "请输入完整的 HTTPS 域名")
	if m == nil || forbiddenHost(m[1]) {
		return "", bad
	}
	labels := strings.Split(m[1], ".")
	for _, v := range labels {
		if !labelPattern.MatchString(v) {
			return "", bad
		}
	}
	if len(labels) < 2 || labels[len(labels)-1][0] < 'a' {
		return "", bad
	}
	out := "https://" + m[1]
	if m[2] != "" {
		port, _ := strconv.Atoi(m[2])
		if port < 1 || port > 65535 {
			return "", bad
		}
		if port != 443 {
			out += ":" + strconv.Itoa(port)
		}
	}
	return out, nil
}
func publicOrigin(a config.Admin) string {
	s := a.Legacy
	if a.Public != nil {
		s = *a.Public
	}
	o, _ := normalize(s)
	return o
}
func browserOrigin(a config.Admin, r *http.Request) string {
	if o := publicOrigin(a); o != "" && strings.TrimPrefix(o, "https://") == r.Host {
		return o
	}
	if r.TLS != nil {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}
func adminSummary(a config.Admin) object {
	return object{"passkey_origin": publicOrigin(a), "passkey_count": len(a.Keys)}
}
func bindOrigin(a *config.Admin, origin string, confirmed bool) error {
	old := publicOrigin(*a)
	if old != origin {
		if len(a.Keys) > 0 && !confirmed {
			return fail(409, "更改绑定域名会退出当前 Passkey 会话，请确认后再保存")
		}
		before, _ := url.Parse(old)
		after, _ := url.Parse(origin)
		if before.Hostname() != after.Hostname() {
			if a.Archived == nil {
				a.Archived = map[string][]config.Credential{}
			}
			if before.Hostname() != "" && len(a.Keys) > 0 {
				a.Archived[before.Hostname()] = a.Keys
			}
			a.Keys = a.Archived[after.Hostname()]
			delete(a.Archived, after.Hostname())
		}
		a.Secret = ""
		if len(a.Keys) > 0 {
			a.Secret = hex.EncodeToString(random(32))
		}
	}
	a.Public = &origin
	a.Legacy = origin
	return nil
}
func sign(a config.Admin, message string) string {
	secret, err := hex.DecodeString(a.Secret)
	if err != nil || len(secret) != 32 {
		return ""
	}
	pass := a.Hash
	if pass == "" {
		pass = env("ANYCAST_ADMIN_PASSWORD", "adminadmin")
	}
	mac := hmac.New(sha256.New, append(secret, pass...))
	mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}
func session(a config.Admin, r *http.Request) bool {
	cookie, err := r.Cookie("anycast_session")
	if err != nil || len(a.Keys) == 0 {
		return false
	}
	parts := strings.Split(cookie.Value, "|")
	if len(parts) != 4 || parts[0] == "" || parts[0] != publicOrigin(a) || parts[0] != browserOrigin(a, r) || len(parts[3]) != 64 {
		return false
	}
	expires, e := strconv.ParseInt(parts[1], 10, 64)
	return e == nil && expires > time.Now().Unix() && equal(parts[3], sign(a, strings.Join(parts[:3], "|")))
}
func authorize(a config.Admin, w http.ResponseWriter, r *http.Request, spa bool) error {
	if session(a, r) {
		if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") != publicOrigin(a) {
			return fail(403, "拒绝跨站请求")
		}
		return nil
	}
	user, pass, ok := r.BasicAuth()
	if ok && equal(user, env("ANYCAST_ADMIN_USERNAME", "admin")) && verifyPassword(a, pass) {
		return nil
	}
	if len(a.Keys) == 0 || ok || r.URL.Path == "/basic" {
		w.Header().Set("WWW-Authenticate", "Basic")
	} else if spa {
		dest := "/login"
		if r.URL.Path == "/inbox" {
			dest += "?next=inbox"
		}
		w.Header().Set("Location", dest)
		return fail(303, "请登录")
	}
	return fail(401, "用户名或密码错误")
}

type challenge struct {
	kind, origin string
	expires      time.Time
}

var algorithms = []protocol.CredentialParameter{{Type: "public-key", Algorithm: -7}, {Type: "public-key", Algorithm: -257}, {Type: "public-key", Algorithm: -8}}
var b64 = base64.RawURLEncoding

func (a *app) passkey(w http.ResponseWriter, r *http.Request, c config.Config) error {
	ad := &c.Admin
	origin := publicOrigin(*ad)
	if origin == "" {
		return fail(400, "请先配置 HTTPS 域名")
	}
	if browserOrigin(*ad, r) != origin || r.Header.Get("Origin") != origin {
		return fail(403, "请通过绑定域名访问")
	}
	u, _ := url.Parse(origin)
	rp := u.Hostname()
	kind := r.PathValue("kind")
	if kind != "register" && kind != "login" {
		return fail(404, "无效操作")
	}
	if kind == "register" && defaultPassword(*ad) {
		return fail(403, "请先修改默认密码")
	}
	if kind == "login" && len(ad.Keys) == 0 {
		return fail(404, "尚未注册 Passkey")
	}
	if r.PathValue("step") == "options" {
		now := time.Now()
		for k, v := range a.challenges {
			if v.expires.Before(now) {
				delete(a.challenges, k)
			}
		}
		if len(a.challenges) >= 128 {
			return fail(429, "尝试过于频繁")
		}
		key := b64.EncodeToString(random(32))
		a.challenges[key] = challenge{kind, origin, now.Add(2 * time.Minute)}
		if kind == "login" {
			return send(w, 200, object{"challenge": key, "rpId": rp, "userVerification": "required"})
		}
		return send(w, 200, object{"challenge": key, "rp": object{"id": rp, "name": "AnyCast"}, "user": object{"id": b64.EncodeToString(random(32)), "name": "admin", "displayName": "admin"}, "pubKeyCredParams": algorithms, "authenticatorSelection": object{"residentKey": "required", "userVerification": "required"}})
	}
	if r.PathValue("step") != "verify" {
		return fail(404, "无效操作")
	}
	var payload struct {
		Challenge  string
		Credential json.RawMessage
	}
	if err := decode(r, &payload); err != nil {
		return err
	}
	key := payload.Challenge
	ch := a.challenges[key]
	delete(a.challenges, key)
	if ch.origin != origin || ch.kind != kind || time.Now().After(ch.expires) {
		return fail(400, "验证已过期")
	}
	invalid := fail(400, "Passkey 验证失败")
	origins := []string{origin}
	if kind == "register" {
		data, e := protocol.ParseCredentialCreationResponseBytes(payload.Credential)
		if e != nil {
			return invalid
		}
		if _, e = data.Verify(key, rp, origins, nil, nil, protocol.TopOriginExplicitVerificationMode, false, true, true, nil, algorithms, protocol.AttestationPolicy{}, protocol.SignaturePolicy{}); e != nil {
			return invalid
		}
		auth := data.Response.AttestationObject.AuthData
		id := b64.EncodeToString(auth.AttData.CredentialID)
		if id != data.ID || id != b64.EncodeToString(data.RawID) {
			return invalid
		}
		for _, k := range ad.Keys {
			if k.ID == id {
				return fail(409, "已注册")
			}
		}
		ad.Keys = append(ad.Keys, config.Credential{ID: id, PublicKey: b64.EncodeToString(auth.AttData.CredentialPublicKey), Count: auth.Counter})
		if ad.Secret == "" {
			ad.Secret = hex.EncodeToString(random(32))
		}
		if err := c.Save(); err != nil {
			return err
		}
		return send(w, 200, adminSummary(*ad))
	}
	data, e := protocol.ParseCredentialRequestResponseBytes(payload.Credential)
	if e != nil || data.ID != b64.EncodeToString(data.RawID) {
		return invalid
	}
	for i, k := range ad.Keys {
		if k.ID != data.ID {
			continue
		}
		pub, err := b64.DecodeString(k.PublicKey)
		if err != nil || data.Verify(key, rp, "", origins, nil, nil, protocol.TopOriginExplicitVerificationMode, false, true, true, pub, protocol.SignaturePolicy{}) != nil {
			return invalid
		}
		count := data.Response.AuthenticatorData.Counter
		if (count != 0 || k.Count != 0) && count <= k.Count {
			return invalid
		}
		ad.Keys[i].Count = count
		msg := fmt.Sprintf("%s|%d|%x", origin, time.Now().Unix()+43200, random(16))
		sig := sign(*ad, msg)
		if sig == "" {
			return invalid
		}
		if err = c.Save(); err != nil {
			return err
		}
		http.SetCookie(w, &http.Cookie{Name: "anycast_session", Value: msg + "|" + sig, Path: "/", MaxAge: 43200, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		return send(w, 200, object{"status": "ok"})
	}
	return invalid
}
