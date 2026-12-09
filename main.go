// 微传助手 · 开源版（weichuan-chat）
// 只含公开功能：公共群聊、朋友圈。无加密、无身份密钥、无服主体系。
// 数据明文 JSON 存于 exe 同目录 data\ 下，打开就能用。
package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFS embed.FS

const (
	maxMsg      = 1000 // 公共群最多保留 1000 条
	maxMoment   = 500  // 朋友圈最多保留 500 条
	maxUpload   = 32 << 20
	maxImg      = 16 << 20
	rateLimitN  = 10 // 每 IP 5 秒内最多 N 条消息
	rateWindow  = 5 * time.Second
)

type Message struct {
	ID     int64    `json:"id"`
	Name   string   `json:"name"`
	Color  string   `json:"color"`
	Text   string   `json:"text"`
	Images []string `json:"images,omitempty"`
	Time   string   `json:"time"`
}

type Moment struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Color    string    `json:"color"`
	Text     string    `json:"text"`
	Images   []string  `json:"images,omitempty"`
	Time     string    `json:"time"`
	Likes    []string  `json:"likes"`
	Comments []Comment `json:"comments"`
}

type Comment struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type Store struct {
	Messages []Message `json:"messages"`
	Moments  []Moment  `json:"moments"`
	NextID   int64     `json:"next_id"`
}

var (
	mu      sync.Mutex
	store   Store
	dataDir string
	rate    = map[string][]time.Time{}
	rateMu  sync.Mutex
	started = time.Now()
)

func main() {
	port := "8000"
	if len(os.Args) > 2 && os.Args[1] == "-port" {
		port = os.Args[2]
	}
	exe, _ := os.Executable()
	dataDir = filepath.Join(filepath.Dir(exe), "data")
	os.MkdirAll(filepath.Join(dataDir, "files"), 0755)
	loadStore()

	mux := http.NewServeMux()
	mux.HandleFunc("/", indexHandler)
	mux.HandleFunc("/api/hello", apiHello)
	mux.HandleFunc("/api/messages", apiMessages)
	mux.HandleFunc("/api/message", apiMessage)
	mux.HandleFunc("/api/upload", apiUpload)
	mux.HandleFunc("/files/", fileHandler)
	mux.HandleFunc("/api/moments", apiMoments)
	mux.HandleFunc("/api/moment", apiMoment)
	mux.HandleFunc("/api/moment/like", apiMomentLike)
	mux.HandleFunc("/api/moment/comment", apiMomentComment)
	mux.HandleFunc("/api/moment/del", apiMomentDel)
	mux.HandleFunc("/api/name/check", apiNameCheck)

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           mux,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	fmt.Printf("微传助手开源版已启动: http://127.0.0.1:%s\n", port)
	fmt.Printf("局域网: http://%s:%s\n", lanIP(), port)
	if err := srv.ListenAndServe(); err != nil {
		fmt.Println("启动失败:", err)
		os.Exit(1)
	}
}

func lanIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "127.0.0.1"
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLoopback() && ipn.IP.To4() != nil {
			return ipn.IP.String()
		}
	}
	return "127.0.0.1"
}

/* ---------- 数据读写（明文 JSON） ---------- */

func loadStore() {
	b, err := os.ReadFile(filepath.Join(dataDir, "store.json"))
	if err != nil {
		return
	}
	_ = json.Unmarshal(b, &store)
	if store.NextID == 0 {
		for _, m := range store.Messages {
			if m.ID > store.NextID {
				store.NextID = m.ID
			}
		}
		for _, m := range store.Moments {
			if m.ID > store.NextID {
				store.NextID = m.ID
			}
		}
	}
}

func saveStore() {
	b, _ := json.Marshal(store)
	tmp := filepath.Join(dataDir, "store.json.tmp")
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return
	}
	_ = os.Rename(tmp, filepath.Join(dataDir, "store.json"))
}

/* ---------- 基础工具 ---------- */

func realIP(r *http.Request) string {
	ip := r.RemoteAddr
	if h, _, err := net.SplitHostPort(ip); err == nil {
		ip = h
	}
	// 经 Cloudflare 等代理时还原真实 IP
	if (ip == "127.0.0.1" || ip == "::1") && r.Header.Get("CF-Connecting-IP") != "" {
		ip = r.Header.Get("CF-Connecting-IP")
	}
	return ip
}

func rateOK(ip string) bool {
	rateMu.Lock()
	defer rateMu.Unlock()
	now := time.Now()
	list := rate[ip]
	cut := 0
	for cut < len(list) && now.Sub(list[cut]) > rateWindow {
		cut++
	}
	list = list[cut:]
	if len(list) >= rateLimitN {
		rate[ip] = list
		return false
	}
	rate[ip] = append(list, now)
	if len(rate) > 5000 { // 防无限膨胀
		for k := range rate {
			delete(rate, k)
		}
	}
	return true
}

func nowStr() string { return time.Now().Format("15:04:05") }

func jsonOut(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

func errOut(w http.ResponseWriter, msg string) {
	jsonOut(w, map[string]interface{}{"ok": false, "error": msg})
}

func cleanName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "访客" + randomSuffix()
	}
	r := []rune(s)
	if len(r) > 20 {
		r = r[:20]
	}
	return string(r)
}

func randomSuffix() string {
	b := make([]byte, 2)
	rand.Read(b)
	return hex.EncodeToString(b)[:3]
}

// safeName: 防路径穿越
func safeName(s string) string {
	return filepath.Base(strings.ReplaceAll(s, "\\", "/"))
}

/* ---------- 静态页面 ---------- */

func indexHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/")
	if p == "" {
		p = "index.html"
	}
	data, err := webFS.ReadFile("web/" + p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := "text/plain; charset=utf-8"
	switch {
	case strings.HasSuffix(p, ".html"):
		ct = "text/html; charset=utf-8"
	case strings.HasSuffix(p, ".js"):
		ct = "text/javascript; charset=utf-8"
	case strings.HasSuffix(p, ".css"):
		ct = "text/css; charset=utf-8"
	case strings.HasSuffix(p, ".png"):
		ct = "image/png"
	case strings.HasSuffix(p, ".svg"):
		ct = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self' data: blob:; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'")
	w.Write(data)
}

func apiHello(w http.ResponseWriter, r *http.Request) {
	jsonOut(w, map[string]interface{}{"ok": true, "app": "weichuan-chat", "uptime": int64(time.Since(started).Seconds())})
}

/* ---------- 群聊 ---------- */

func apiMessages(w http.ResponseWriter, r *http.Request) {
	since, _ := strconvParse(r.URL.Query().Get("since"))
	mu.Lock()
	defer mu.Unlock()
	list := []Message{}
	for _, m := range store.Messages {
		if m.ID > since {
			list = append(list, m)
		}
	}
	jsonOut(w, map[string]interface{}{"ok": true, "list": list, "next": store.NextID})
}

func apiMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !rateOK(realIP(r)) {
		errOut(w, "发太快了，歇几秒")
		return
	}
	var req struct {
		Name  string   `json:"name"`
		Color string   `json:"color"`
		Text  string   `json:"text"`
		Images []string `json:"images"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req) != nil {
		errOut(w, "格式不对")
		return
	}
	req.Name = cleanName(req.Name)
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" && len(req.Images) == 0 {
		errOut(w, "内容不能为空")
		return
	}
	if len([]rune(req.Text)) > 2000 {
		req.Text = string([]rune(req.Text)[:2000])
	}
	imgs := []string{}
	for _, im := range req.Images {
		imgs = append(imgs, safeName(im))
	}
	mu.Lock()
	store.NextID++
	m := Message{ID: store.NextID, Name: req.Name, Color: req.Color, Text: req.Text, Images: imgs, Time: nowStr()}
	store.Messages = append(store.Messages, m)
	if len(store.Messages) > maxMsg {
		store.Messages = store.Messages[len(store.Messages)-maxMsg:]
	}
	mu.Unlock()
	saveStore()
	jsonOut(w, map[string]interface{}{"ok": true, "msg": m})
}

func apiUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !rateOK(realIP(r)) {
		errOut(w, "发太快了，歇几秒")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	if err := r.ParseMultipartForm(maxUpload); err != nil {
		errOut(w, "文件太大（上限 32MB）")
		return
	}
	f, h, err := r.FormFile("file")
	if err != nil {
		errOut(w, "没收到文件")
		return
	}
	defer f.Close()
	name := safeName(h.Filename)
	if name == "" || name == "." {
		errOut(w, "文件名不对")
		return
	}
	id := time.Now().UnixNano()
	ext := strings.ToLower(filepath.Ext(name))
	if ext != "" {
		ext = strings.TrimPrefix(ext, ".")
	}
	storeName := fmt.Sprintf("%d_%s", id, name)
	dest := filepath.Join(dataDir, "files", storeName)
	out, err := os.Create(dest)
	if err != nil {
		errOut(w, "存不了")
		return
	}
	_, err = io.Copy(out, io.LimitReader(f, maxUpload))
	out.Close()
	if err != nil {
		os.Remove(dest)
		errOut(w, "上传失败")
		return
	}
	url := "/files/" + storeName
	jsonOut(w, map[string]interface{}{"ok": true, "url": url, "name": name, "ext": ext})
}

func fileHandler(w http.ResponseWriter, r *http.Request) {
	name := safeName(strings.TrimPrefix(r.URL.Path, "/files/"))
	p := filepath.Join(dataDir, "files", name)
	if !strings.HasPrefix(p, filepath.Join(dataDir, "files")) {
		http.NotFound(w, r)
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := "application/octet-stream"
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		ct = "image/png"
	case ".jpg", ".jpeg":
		ct = "image/jpeg"
	case ".gif":
		ct = "image/gif"
	case ".webp":
		ct = "image/webp"
	case ".svg", ".html", ".htm", ".xml":
		ct = "text/plain; charset=utf-8" // 防存储型 XSS
	case ".mp4":
		ct = "video/mp4"
	case ".mp3":
		ct = "audio/mpeg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", `inline; filename="`+name+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Write(data)
}

/* ---------- 朋友圈 ---------- */

func apiMoments(w http.ResponseWriter, r *http.Request) {
	mu.Lock()
	defer mu.Unlock()
	list := []Moment{}
	list = append(list, store.Moments...)
	sort.Slice(list, func(i, j int) bool { return list[i].ID > list[j].ID })
	jsonOut(w, map[string]interface{}{"ok": true, "list": list})
}

func apiMoment(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !rateOK(realIP(r)) {
		errOut(w, "发太快了，歇几秒")
		return
	}
	var req struct {
		Name   string   `json:"name"`
		Color  string   `json:"color"`
		Text   string   `json:"text"`
		Images []string `json:"images"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req) != nil {
		errOut(w, "格式不对")
		return
	}
	req.Name = cleanName(req.Name)
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" && len(req.Images) == 0 {
		errOut(w, "内容不能为空")
		return
	}
	if len([]rune(req.Text)) > 2000 {
		req.Text = string([]rune(req.Text)[:2000])
	}
	imgs := []string{}
	for _, im := range req.Images {
		imgs = append(imgs, safeName(im))
	}
	mu.Lock()
	store.NextID++
	m := Moment{ID: store.NextID, Name: req.Name, Color: req.Color, Text: req.Text, Images: imgs, Time: nowStr(), Likes: []string{}, Comments: []Comment{}}
	store.Moments = append(store.Moments, m)
	if len(store.Moments) > maxMoment {
		store.Moments = store.Moments[len(store.Moments)-maxMoment:]
	}
	mu.Unlock()
	saveStore()
	jsonOut(w, map[string]interface{}{"ok": true, "moment": m})
}

func apiMomentLike(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req) != nil {
		errOut(w, "格式不对")
		return
	}
	req.Name = cleanName(req.Name)
	mu.Lock()
	defer mu.Unlock()
	for i := range store.Moments {
		if store.Moments[i].ID == req.ID {
			likes := store.Moments[i].Likes
			found := false
			for _, l := range likes {
				if l == req.Name {
					found = true
					break
				}
			}
			if found {
				store.Moments[i].Likes = removeStr(likes, req.Name)
			} else {
				store.Moments[i].Likes = append(likes, req.Name)
			}
			saveStore()
			jsonOut(w, map[string]interface{}{"ok": true})
			return
		}
	}
	errOut(w, "这条动态不存在")
}

func apiMomentComment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
		Text string `json:"text"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req) != nil {
		errOut(w, "格式不对")
		return
	}
	req.Name = cleanName(req.Name)
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" {
		errOut(w, "评论不能为空")
		return
	}
	if len([]rune(req.Text)) > 500 {
		req.Text = string([]rune(req.Text)[:500])
	}
	mu.Lock()
	defer mu.Unlock()
	for i := range store.Moments {
		if store.Moments[i].ID == req.ID {
			store.Moments[i].Comments = append(store.Moments[i].Comments, Comment{Name: req.Name, Text: req.Text})
			saveStore()
			jsonOut(w, map[string]interface{}{"ok": true})
			return
		}
	}
	errOut(w, "这条动态不存在")
}

func apiMomentDel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req) != nil {
		errOut(w, "格式不对")
		return
	}
	req.Name = cleanName(req.Name)
	mu.Lock()
	defer mu.Unlock()
	for i := range store.Moments {
		if store.Moments[i].ID == req.ID {
			if store.Moments[i].Name != req.Name {
				errOut(w, "只能删自己的动态")
				return
			}
			store.Moments = append(store.Moments[:i], store.Moments[i+1:]...)
			saveStore()
			jsonOut(w, map[string]interface{}{"ok": true})
			return
		}
	}
	errOut(w, "这条动态不存在")
}

func apiNameCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&req) != nil {
		errOut(w, "格式不对")
		return
	}
	n := cleanName(req.Name)
	if len([]rune(strings.TrimSpace(req.Name))) > 20 {
		errOut(w, "名字最长 20 个字符")
		return
	}
	jsonOut(w, map[string]interface{}{"ok": true, "name": n})
}

func removeStr(list []string, s string) []string {
	out := list[:0]
	for _, v := range list {
		if v != s {
			out = append(out, v)
		}
	}
	return out
}

func strconvParse(s string) (int64, error) {
	var n int64
	_, err := fmt.Sscanf(s, "%d", &n)
	return n, err
}
