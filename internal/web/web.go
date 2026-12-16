package web

import (
	"bytes"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"purecho-go/internal/auth"
	"purecho-go/internal/config"
	"purecho-go/internal/model"
	"purecho-go/internal/services/data"
	"purecho-go/internal/services/markdown"
	"purecho-go/internal/services/search"
	"purecho-go/internal/store"
)

type App struct {
	db                   *store.Store
	cfg                  config.Config
	templates            *template.Template
	localHead            template.HTML
	staticDir, backupDir string
	sessions             auth.Manager
	logins               loginLimiter
}

func New(db *store.Store, cfg config.Config, templateDir, staticDir, backupDir string, sessions auth.Manager) (*App, error) {
	files, err := filepath.Glob(filepath.Join(templateDir, "*.html"))
	if err != nil {
		return nil, err
	}
	localHead, err := loadLocalHead(filepath.Join(templateDir, "_local_head.html"))
	if err != nil {
		return nil, err
	}
	pageFiles := make([]string, 0, len(files))
	for _, file := range files {
		if filepath.Base(file) != "_local_head.html" {
			pageFiles = append(pageFiles, file)
		}
	}
	if len(pageFiles) == 0 {
		return nil, fmt.Errorf("no Go templates found in %s", templateDir)
	}
	t, err := template.New("root").Funcs(template.FuncMap{"date": func(t time.Time, layout string) string {
		if t.IsZero() {
			return ""
		}
		return t.Format(layout)
	}, "html": func(s string) template.HTML { return template.HTML(s) }, "tagURL": func(s string) string { return "/tag/" + url.PathEscape(s) }, "seq": func(n int) []int {
		out := make([]int, n)
		for i := range out {
			out[i] = i + 1
		}
		return out
	}, "dict": func(values ...any) map[string]any {
		out := make(map[string]any, len(values)/2)
		for i := 0; i+1 < len(values); i += 2 {
			key, ok := values[i].(string)
			if ok {
				out[key] = values[i+1]
			}
		}
		return out
	}}).ParseFiles(pageFiles...)
	if err != nil {
		return nil, err
	}
	sessions.Secure = sessions.Secure || cfg.Production
	return &App{db: db, cfg: cfg, templates: t, localHead: localHead, staticDir: staticDir, backupDir: backupDir, sessions: sessions}, nil
}

func loadLocalHead(path string) (template.HTML, error) {
	content, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return template.HTML(content), nil
}
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir(a.staticDir))))
	mux.HandleFunc("/", a.index)
	mux.HandleFunc("/post/", a.post)
	mux.HandleFunc("/page/", a.page)
	mux.HandleFunc("/tag/", a.tag)
	mux.HandleFunc("/tags", a.tags)
	mux.HandleFunc("/feed.xml", a.feed)
	mux.HandleFunc("/sitemap.xml", a.sitemap)
	mux.HandleFunc("/login", a.login)
	mux.HandleFunc("/logout", a.logout)
	mux.HandleFunc("/change-password", a.changePassword)
	mux.HandleFunc("/admin", a.adminRoot)
	mux.HandleFunc("/admin/posts", a.adminPosts)
	mux.HandleFunc("/admin/pages", a.adminPages)
	mux.HandleFunc("/admin/write", a.write)
	mux.HandleFunc("/admin/password", a.passwordPage)
	mux.HandleFunc("/admin/export", a.export)
	mux.HandleFunc("/admin/export/clear", a.exportClear)
	mux.HandleFunc("/admin/import", a.importBackup)
	mux.HandleFunc("/edit/", a.edit)
	mux.HandleFunc("/delete/", a.delete)
	mux.HandleFunc("/api/tags", a.apiTags)
	return a.ensureCSRF(mux)
}
func (a *App) ensureCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie := a.sessions.CSRFToken(r)
		if r.Method != http.MethodPost {
			if cookie == "" {
				token := a.sessions.NewToken()
				a.sessions.Set(w, "purecho_csrf", token, 86400*30)
				r.AddCookie(&http.Cookie{Name: "purecho_csrf", Value: a.sessions.CookieValue("purecho_csrf", token)})
			}
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path != "/login" && !a.requireAdmin(w, r) {
			return
		}
		if cookie == "" {
			http.Error(w, "CSRF token validation failed", http.StatusForbidden)
			return
		}
		isImport := r.URL.Path == "/admin/import"
		limit := int64(8 << 20)
		if isImport {
			// Leave room for multipart headers and the CSRF field.
			limit = data.MaxBackupBytes + (1 << 20)
		}
		if r.ContentLength > limit {
			http.Error(w, "请求体过大", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		var err error
		if isImport {
			err = r.ParseMultipartForm(1 << 20)
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
		} else {
			err = r.ParseForm()
		}
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) || errors.Is(err, multipart.ErrMessageTooLarge) {
				http.Error(w, "请求体过大", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(w, "表单错误", http.StatusBadRequest)
			}
			return
		}
		if subtle.ConstantTimeCompare([]byte(cookie), []byte(r.PostForm.Get("csrf_token"))) != 1 {
			http.Error(w, "CSRF token validation failed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (a *App) isAdmin(r *http.Request) bool {
	session := a.sessions.Get(r, "purecho_auth")
	if session == "" {
		return false
	}
	binding, hash, err := a.db.AdminSession(r.Context(), session)
	return err == nil && subtle.ConstantTimeCompare([]byte(binding), []byte(a.sessions.PasswordSession(hash))) == 1
}
func (a *App) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if a.isAdmin(r) {
		return true
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
	return false
}
func (a *App) pageData(r *http.Request, title string) model.PageData {
	var d model.PageData
	d.Title = title
	d.Year = time.Now().Year()
	d.Config.SiteTitle = a.cfg.Title
	d.Config.Description = a.cfg.Description
	d.Config.SiteURL = a.cfg.SiteURL
	d.Config.FaviconURL = a.cfg.FaviconURL
	d.CSRF = a.sessions.CSRFToken(r)
	d.LocalHead = a.localHead
	d.Flash = r.URL.Query().Get("message")
	pages, _ := a.db.NavigationPages(r.Context())
	d.Pages = pages
	return d
}
func (a *App) render(w http.ResponseWriter, r *http.Request, name string, d model.PageData) {
	a.renderStatus(w, name, d, http.StatusOK)
}
func (a *App) renderStatus(w http.ResponseWriter, name string, d model.PageData, status int) {
	d.TemplateName = name
	// Admin templates are only rendered by handlers that already checked access.
	d.AdminLayout = strings.HasPrefix(name, "admin_") || name == "edit.html"
	if !d.AdminLayout {
		d.Post.Tags = visibleTags(d.Post.Tags)
		for i := range d.Posts {
			d.Posts[i].Tags = visibleTags(d.Posts[i].Tags)
		}
		for i := range d.SearchResults {
			d.SearchResults[i].Post.Tags = visibleTags(d.SearchResults[i].Post.Tags)
		}
	}
	var content bytes.Buffer
	if err := a.templates.ExecuteTemplate(&content, "base.html", d); err != nil {
		internalError(w, fmt.Errorf("template %s: %w", name, err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = content.WriteTo(w)
}

func internalError(w http.ResponseWriter, err error) {
	log.Print(err)
	http.Error(w, "服务器处理请求失败", http.StatusInternalServerError)
}
func (a *App) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	d := a.pageData(r, a.cfg.Title)
	d.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	page := positiveInt(r.URL.Query().Get("page"), 1)
	if err := a.loadListing(r, &d, false, false, 16, page); err != nil {
		internalError(w, err)
		return
	}
	a.render(w, r, "index.html", d)
}

func (a *App) loadListing(r *http.Request, d *model.PageData, pages, byUpdated bool, per, page int) error {
	ctx := r.Context()
	if d.Query != "" && !pages {
		return a.loadSearch(r, d, per, page, byUpdated)
	}
	tx, err := a.db.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	total, err := store.CountPosts(ctx, tx, pages)
	if err != nil {
		return err
	}
	start, _ := setPagination(d, total, per, page)
	d.Posts, err = store.PostsPage(ctx, tx, pages, byUpdated, per, start)
	return err
}

func (a *App) loadSearch(r *http.Request, d *model.PageData, per, page int, byUpdated bool) error {
	ctx := r.Context()
	tx, err := a.db.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	type match struct {
		id    int64
		score float64
	}
	matcher := search.NewMatcher(d.Query)
	var matches []match
	err = store.VisitArticlesForSearch(ctx, tx, byUpdated, func(post model.Post) {
		if score := matcher.Score(post); score > 0 {
			matches = append(matches, match{post.ID, score})
		}
	})
	if err != nil {
		return err
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	start, end := setPagination(d, len(matches), per, page)
	ids := make([]int64, 0, end-start)
	for _, match := range matches[start:end] {
		ids = append(ids, match.id)
	}
	posts, err := store.ArticlesByID(ctx, tx, ids)
	if err != nil {
		return err
	}
	for _, post := range posts {
		d.SearchResults = append(d.SearchResults, matcher.Match(post))
	}
	return nil
}
func (a *App) post(w http.ResponseWriter, r *http.Request) {
	a.renderArticle(w, r, "/post/", false)
}
func (a *App) page(w http.ResponseWriter, r *http.Request) {
	a.renderArticle(w, r, "/page/", true)
}
func (a *App) renderArticle(w http.ResponseWriter, r *http.Request, prefix string, isPage bool) {
	slug := strings.TrimPrefix(r.URL.Path, prefix)
	if slug == "" || strings.Contains(slug, "/") {
		http.NotFound(w, r)
		return
	}
	p, e := a.db.GetPost(r.Context(), slug, isPage)
	if !isPage && errors.Is(e, sql.ErrNoRows) {
		if _, err := a.db.GetPost(r.Context(), slug, true); err == nil {
			http.Redirect(w, r, "/page/"+url.PathEscape(slug), http.StatusMovedPermanently)
			return
		}
	}
	if e != nil {
		http.NotFound(w, r)
		return
	}
	if isPage && store.ValidExternalURL(p.ExternalURL) {
		http.Redirect(w, r, p.ExternalURL, http.StatusFound)
		return
	}
	d := a.pageData(r, p.Title)
	d.Post = p
	d.Content = markdown.Render(p.Content)
	a.render(w, r, "post.html", d)
}
func (a *App) tag(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/tag/")
	if !store.ValidTagName(name) {
		http.NotFound(w, r)
		return
	}
	selected, err := a.db.TagByName(r.Context(), name)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	posts, err := a.db.PostsByTag(r.Context(), name)
	if err != nil {
		internalError(w, err)
		return
	}
	d := a.pageData(r, name+" - "+a.cfg.Title)
	d.Tag = selected
	d.Posts = posts
	a.render(w, r, "tag.html", d)
}
func (a *App) tags(w http.ResponseWriter, r *http.Request) {
	ts, e := a.db.Tags(r.Context())
	if e != nil {
		internalError(w, e)
		return
	}
	d := a.pageData(r, "标签云 - "+a.cfg.Title)
	d.Tags = slices.DeleteFunc(visibleTags(ts), func(tag model.Tag) bool { return tag.Count == 0 })
	a.render(w, r, "tags.html", d)
}
func (a *App) adminRoot(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if message := r.URL.Query().Get("message"); message != "" {
		redirectMessage(w, r, "/admin/posts", message)
		return
	}
	http.Redirect(w, r, "/admin/posts", http.StatusSeeOther)
}
func (a *App) adminPosts(w http.ResponseWriter, r *http.Request) { a.adminList(w, r, false) }
func (a *App) adminPages(w http.ResponseWriter, r *http.Request) { a.adminList(w, r, true) }
func (a *App) adminList(w http.ResponseWriter, r *http.Request, pages bool) {
	if !a.requireAdmin(w, r) {
		return
	}
	d := a.pageData(r, "管理后台")
	d.ViewType = "posts"
	if pages {
		d.ViewType = "pages"
		d.Title = "管理页面 - 管理后台"
	} else {
		d.Title = "管理文章 - 管理后台"
	}
	d.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	page := positiveInt(r.URL.Query().Get("page"), 1)
	if err := a.loadListing(r, &d, pages, true, 10, page); err != nil {
		internalError(w, err)
		return
	}
	a.render(w, r, "admin_posts.html", d)
}
func (a *App) write(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if r.Method == http.MethodPost {
		rawURL := strings.TrimSpace(r.PostForm.Get("slug"))
		p, message := a.savePostForm(r, model.Post{}, rawURL)
		if message != "" {
			d := a.pageData(r, "撰写内容")
			d.Post = p
			d.FormURL = rawURL
			d.FormTags = r.PostForm.Get("tags")
			d.Flash = message
			a.render(w, r, "admin_write.html", d)
			return
		}
		http.Redirect(w, r, adminListPath(p.IsPage), http.StatusSeeOther)
		return
	}
	d := a.pageData(r, "撰写内容")
	a.render(w, r, "admin_write.html", d)
}

func (a *App) savePostForm(r *http.Request, previous model.Post, field string) (model.Post, string) {
	p, message := postFromForm(r, previous, field)
	if message != "" {
		return p, message
	}
	tags := strings.Split(r.PostForm.Get("tags"), ",")
	if !p.IsPage {
		for _, tag := range tags {
			if strings.TrimSpace(tag) != "" && !store.ValidTagName(tag) {
				return p, "标签不能使用单个点或两个点"
			}
		}
	}
	err := a.db.SavePost(r.Context(), &p, tags)
	switch {
	case errors.Is(err, store.ErrDuplicateSlug):
		return p, "URL 标识已被使用"
	case err != nil:
		log.Printf("save post: %v", err)
		return p, "保存失败，请稍后再试"
	default:
		return p, ""
	}
}

func postFromForm(r *http.Request, previous model.Post, field string) (model.Post, string) {
	p := previous
	p.Title = strings.TrimSpace(r.PostForm.Get("title"))
	p.Content = r.PostForm.Get("content")
	p.IsPage = r.PostForm.Get("is_page") == "1"
	p.ExternalURL = ""
	switch {
	case store.ValidExternalURL(field):
		if !p.IsPage {
			return p, "外链地址只用于独立页面"
		}
		p.ExternalURL = field
		if previous.ExternalURL == "" {
			p.Slug = fmt.Sprintf("link-%d", time.Now().UnixNano())
		}
	case field == "" && p.ID == 0:
		// The store allocates the slug together with the new row.
	case field == "" && p.IsPage && previous.ExternalURL != "":
		// Clearing an external destination restores the page at its existing URL.
	case store.ValidSlug(field):
		p.Slug = field
	default:
		return p, "URL 标识只允许英文字母、数字、下划线和连字符。独立页面也可以填写完整的 HTTP 或 HTTPS 地址"
	}
	if p.Title == "" {
		return p, "请填写标题"
	}
	if p.ExternalURL == "" && strings.TrimSpace(p.Content) == "" {
		return p, "请填写正文，或者为独立页面填写外链地址"
	}
	return p, ""
}

func (a *App) edit(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	id, e := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/edit/"), 10, 64)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	p, e := a.db.GetByID(r.Context(), id)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	returnTo := adminListPath(p.IsPage)
	if requested := r.URL.Query().Get("return_to"); requested == "/admin/posts" || requested == "/admin/pages" {
		returnTo = requested
	}
	if r.Method == http.MethodPost {
		if requested := r.FormValue("return_to"); requested == "/admin/posts" || requested == "/admin/pages" {
			returnTo = requested
		}
		rawURL := strings.TrimSpace(r.PostForm.Get("slug"))
		p, message := a.savePostForm(r, p, rawURL)
		if message != "" {
			title := "编辑文章"
			if p.IsPage {
				title = "编辑页面"
			}
			d := a.pageData(r, title)
			d.Post = p
			d.FormURL = rawURL
			d.FormTags = r.PostForm.Get("tags")
			d.ReturnTo = returnTo
			d.Flash = message
			a.render(w, r, "edit.html", d)
			return
		}
		http.Redirect(w, r, returnTo, http.StatusSeeOther)
		return
	}
	title := "编辑文章"
	if p.IsPage {
		title = "编辑页面"
	}
	d := a.pageData(r, title)
	d.Post = p
	d.FormURL = p.Slug
	d.FormTags = strings.Join(tagNames(p.Tags), ",")
	if p.ExternalURL != "" {
		d.FormURL = p.ExternalURL
	}
	d.ReturnTo = returnTo
	a.render(w, r, "edit.html", d)
}

func adminListPath(isPage bool) string {
	if isPage {
		return "/admin/pages"
	}
	return "/admin/posts"
}
func (a *App) delete(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", 405)
		return
	}
	id, e := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/delete/"), 10, 64)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	p, e := a.db.GetByID(r.Context(), id)
	if errors.Is(e, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if e != nil {
		internalError(w, e)
		return
	}
	if e = a.db.DeletePost(r.Context(), id); e != nil {
		internalError(w, e)
		return
	}
	http.Redirect(w, r, adminListPath(p.IsPage), http.StatusSeeOther)
}
func (a *App) login(w http.ResponseWriter, r *http.Request) {
	if a.isAdmin(r) {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return
	}
	d := a.pageData(r, "登录 - "+a.cfg.Title)
	if r.Method == http.MethodPost {
		key := r.RemoteAddr
		if host, _, err := net.SplitHostPort(key); err == nil {
			key = host
		}
		finish, retryAfter := a.logins.reserve(key, time.Now())
		if finish == nil {
			w.Header().Set("Retry-After", strconv.Itoa(int((retryAfter+time.Second-1)/time.Second)))
			d.Flash = "登录请求过多，请稍后再试"
			a.renderStatus(w, "login.html", d, http.StatusTooManyRequests)
			return
		}
		success := false
		defer func() { finish(success) }()
		hash, err := a.db.PasswordHash(r.Context())
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			internalError(w, err)
			return
		}
		if err == nil && auth.VerifyPassword(hash, r.PostForm.Get("password")) {
			const sessionLifetime = 30 * 24 * time.Hour
			token := a.sessions.NewToken()
			if token == "" {
				internalError(w, errors.New("could not generate an administrator session token"))
				return
			}
			if err := a.db.CreateAdminSession(r.Context(), token, a.sessions.PasswordSession(hash), time.Now().Add(sessionLifetime)); err != nil {
				internalError(w, err)
				return
			}
			success = true
			a.sessions.Set(w, "purecho_auth", token, int(sessionLifetime/time.Second))
			http.Redirect(w, r, "/admin", http.StatusSeeOther)
			return
		}
		d.Flash = "密码错误"
	}
	a.render(w, r, "login.html", d)
}
func (a *App) logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", 405)
		return
	}
	if token := a.sessions.Get(r, "purecho_auth"); token != "" {
		if err := a.db.DeleteAdminSession(r.Context(), token); err != nil {
			internalError(w, err)
			return
		}
	}
	a.sessions.Clear(w, "purecho_auth")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
func (a *App) passwordPage(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	d := a.pageData(r, "修改密码")
	a.render(w, r, "admin_password.html", d)
}
func (a *App) changePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireAdmin(w, r) {
		return
	}
	err := a.db.ChangePassword(r.PostForm.Get("old_password"), r.PostForm.Get("new_password"))
	if errors.Is(err, store.ErrShortPassword) || errors.Is(err, store.ErrIncorrectPassword) {
		redirectMessage(w, r, "/admin/password", err.Error())
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	a.sessions.Clear(w, "purecho_auth")
	redirectMessage(w, r, "/login", "密码修改成功，请重新登录")
}

func redirectMessage(w http.ResponseWriter, r *http.Request, path, message string) {
	http.Redirect(w, r, path+"?"+url.Values{"message": {message}}.Encode(), http.StatusSeeOther)
}
func (a *App) export(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if r.Method == http.MethodGet {
		a.render(w, r, "admin_export.html", a.pageData(r, "导出数据"))
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	path, _, _, e := data.Export(r.Context(), a.db, a.backupDir)
	if e != nil {
		internalError(w, e)
		return
	}
	a.serveBackup(w, r, path)
}
func (a *App) exportClear(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if r.Method != http.MethodPost || r.FormValue("confirm_clear") != "1" {
		http.Redirect(w, r, "/admin/export?message=请确认清空操作", http.StatusSeeOther)
		return
	}
	path, _, _, e := data.ExportAndClear(r.Context(), a.db, a.backupDir)
	if errors.Is(e, data.ErrBackupChanged) {
		d := a.pageData(r, "导出数据")
		d.Flash = "备份生成期间内容有变化，已保留站点内容。请重新发起导出并清空。"
		a.renderStatus(w, "admin_export.html", d, http.StatusConflict)
		return
	}
	if errors.Is(e, data.ErrBackupNotRestorable) {
		d := a.pageData(r, "导出数据")
		d.Flash = "备份未通过恢复校验，站点内容已保留。请检查旧记录的 URL 标识、外链或备份大小。"
		a.renderStatus(w, "admin_export.html", d, http.StatusConflict)
		return
	}
	if e != nil {
		internalError(w, e)
		return
	}
	a.serveBackup(w, r, path)
}

func (a *App) serveBackup(w http.ResponseWriter, r *http.Request, path string) {
	name := filepath.Base(path)
	w.Header().Set("Content-Type", mime.TypeByExtension(filepath.Ext(name)))
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeFile(w, r, path)
}
func (a *App) importBackup(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if r.Method == http.MethodGet {
		a.render(w, r, "admin_import.html", a.pageData(r, "导入数据"))
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	f, header, e := r.FormFile("file")
	if e != nil {
		http.Error(w, "请选择要导入的文件", 400)
		return
	}
	defer f.Close()
	if !strings.HasSuffix(strings.ToLower(header.Filename), ".json") {
		http.Error(w, "请选择JSON格式的文件", http.StatusBadRequest)
		return
	}
	b, e := data.Load(f)
	if e == nil {
		var n int
		n, e = data.Import(r.Context(), a.db, b)
		if e == nil {
			redirectMessage(w, r, "/admin/posts", fmt.Sprintf("导入成功：%d 条记录", n))
			return
		}
	}
	d := a.pageData(r, "导入数据")
	d.Flash = "导入失败，请检查 JSON 备份格式"
	if errors.Is(e, data.ErrBackupNotRestorable) {
		d.Flash = "备份包含重复的 URL 标识或无效的外链地址"
	}
	log.Printf("import backup: %v", e)
	a.render(w, r, "admin_import.html", d)
}
func (a *App) apiTags(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	tags, e := a.db.Tags(r.Context())
	if e != nil {
		internalError(w, e)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(struct {
		Tags []string `json:"tags"`
	}{Tags: tagNames(tags)}); err != nil {
		log.Printf("encode tags response: %v", err)
	}
}

func setPagination(d *model.PageData, total, per, page int) (start, end int) {
	d.TotalResults = total
	d.PagesCount = max(1, (total+per-1)/per)
	page = min(max(1, page), d.PagesCount)
	start = (page - 1) * per
	end = min(start+per, total)
	d.Page = page
	d.HasPrev = page > 1
	d.HasNext = page < d.PagesCount
	d.PrevPage = page - 1
	d.NextPage = page + 1
	return start, end
}
func positiveInt(s string, fallback int) int {
	n, e := strconv.Atoi(s)
	if e != nil || n < 1 {
		return fallback
	}
	return n
}
func visibleTags(tags []model.Tag) []model.Tag {
	return slices.DeleteFunc(tags, func(tag model.Tag) bool { return !store.ValidTagName(tag.Name) })
}

func tagNames(tags []model.Tag) []string {
	names := make([]string, 0, len(tags))
	for _, tag := range tags {
		if store.ValidTagName(tag.Name) {
			names = append(names, tag.Name)
		}
	}
	return names
}
func (a *App) feed(w http.ResponseWriter, r *http.Request) {
	posts, e := a.db.RecentArticles(r.Context(), 10)
	if e != nil {
		internalError(w, e)
		return
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><title>`+xmlEscape(a.cfg.Title)+`</title><link>`+xmlEscape(a.cfg.SiteURL)+`</link><description>`+xmlEscape(a.cfg.Description)+`</description><language>zh-CN</language>`)
	for _, p := range posts {
		postURL := xmlEscape(a.cfg.SiteURL + "/post/" + url.PathEscape(p.Slug))
		content := strings.ReplaceAll(markdown.Render(p.Content), "]]>", "]]]]><![CDATA[>")
		fmt.Fprintf(w, "<item><title>%s</title><link>%s</link><guid>%s</guid>", xmlEscape(p.Title), postURL, postURL)
		if !p.CreatedAt.IsZero() {
			fmt.Fprintf(w, "<pubDate>%s</pubDate>", chinaWallTime(p.CreatedAt).Format(time.RFC1123Z))
		}
		fmt.Fprintf(w, "<content:encoded><![CDATA[%s]]></content:encoded>", content)
		for _, tag := range p.Tags {
			fmt.Fprintf(w, "<category>%s</category>", xmlEscape(tag.Name))
		}
		fmt.Fprint(w, "</item>")
	}
	fmt.Fprint(w, "</channel></rss>")
}
func (a *App) sitemap(w http.ResponseWriter, r *http.Request) {
	posts, e := a.db.SitemapPosts(r.Context())
	if e != nil {
		internalError(w, e)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>`+xmlEscape(a.cfg.SiteURL)+`/</loc></url>`)
	for _, p := range posts {
		path := "/post/"
		if p.IsPage {
			path = "/page/"
		}
		fmt.Fprintf(w, "<url><loc>%s%s%s</loc>", xmlEscape(a.cfg.SiteURL), path, url.PathEscape(p.Slug))
		if !p.UpdatedAt.IsZero() {
			fmt.Fprintf(w, "<lastmod>%s</lastmod>", p.UpdatedAt.Format("2006-01-02"))
		}
		fmt.Fprint(w, "</url>")
	}
	fmt.Fprint(w, "</urlset>")
}
func chinaWallTime(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.FixedZone("CST", 8*60*60))
}
func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;").Replace(s)
}
