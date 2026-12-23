package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

type issueLink struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

const shareEligibleIssue = ` FROM issue i
 JOIN member m ON m.workspace_id=i.workspace_id AND m.user_id=i.creator_id
 LEFT JOIN project p ON p.workspace_id=i.workspace_id AND p.id=i.project_id
 WHERE i.creator_type='member' AND m.role IN ('owner','admin','member')
 AND (i.project_id IS NULL OR p.visibility='workspace') `

func (h *Handler) IssuePublicLink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	uid := requestUserID(r)
	actor, _ := h.resolveActor(r, uid, uuidToString(issue.WorkspaceID))
	if actsAsAgent(r, actor) || issue.CreatorType != "member" || uuidToString(issue.CreatorID) != uid {
		writeError(w, 403, "Only the issue creator can manage a public link")
		return
	}
	ctx := r.Context()
	var eligible bool
	if err := h.DB.QueryRow(ctx, "SELECT EXISTS(SELECT 1"+shareEligibleIssue+" AND i.id=$1 AND i.workspace_id=$2)", issue.ID, issue.WorkspaceID).Scan(&eligible); err != nil {
		writeError(w, 500, "Could not check issue visibility")
		return
	}
	if !eligible {
		writeError(w, 403, "Sharing requires a workspace-visible issue")
		return
	}
	if r.Method == http.MethodDelete {
		err := h.Queries.RevokeIssuePublicLink(ctx, db.RevokeIssuePublicLinkParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
		if err != nil {
			writeError(w, 500, "Could not revoke public link")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var link issueLink
	err := h.DB.QueryRow(ctx, `SELECT origin||'/s/'||token, expires_at FROM issue_public_link
 WHERE workspace_id=$1 AND issue_id=$2 AND expires_at>now() AND lease_until>now()`, issue.WorkspaceID, issue.ID).Scan(&link.URL, &link.ExpiresAt)
	if err == nil {
		writeJSON(w, 200, map[string]any{"link": link})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 500, "Could not read public link")
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, 200, map[string]any{"link": nil})
		return
	}

	h.shareTunnel.Lock()
	defer h.shareTunnel.Unlock()
	origin, err := h.startShareTunnel(ctx)
	if err != nil {
		writeError(w, 503, "Could not start Quick Tunnel. Check that cloudflared is installed and can reach Cloudflare.")
		return
	}
	err = h.createIssueLink(r, issue, origin, &link)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 409, "Issue access changed")
		return
	}
	if err != nil {
		writeError(w, 500, "Could not create public link")
		return
	}
	writeJSON(w, 200, map[string]any{"link": link})
}

func (h *Handler) createIssueLink(r *http.Request, issue db.Issue, origin string, link *issueLink) error {
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Serialize with project visibility changes and issue moves, including concurrent creates on another replica.
	var ok bool
	if issue.ProjectID.Valid {
		err = tx.QueryRow(ctx, `SELECT true FROM project WHERE id=$1 AND workspace_id=$2 AND visibility='workspace' FOR SHARE`, issue.ProjectID, issue.WorkspaceID).Scan(&ok)
		if err != nil {
			return err
		}
	}
	err = tx.QueryRow(ctx, "SELECT true"+shareEligibleIssue+` AND i.id=$1 AND i.workspace_id=$2 AND i.creator_id=$3 AND i.project_id IS NOT DISTINCT FROM $4 FOR UPDATE OF i`, issue.ID, issue.WorkspaceID, issue.CreatorID, issue.ProjectID).Scan(&ok)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM issue_public_link WHERE issue_id=$1 AND (expires_at<=now() OR lease_until<=now())`, issue.ID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO issue_public_link(issue_id,workspace_id,project_id,origin) VALUES ($1,$2,$3,$4) ON CONFLICT(issue_id) DO NOTHING`, issue.ID, issue.WorkspaceID, issue.ProjectID, origin)
	if err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `SELECT origin||'/s/'||token,expires_at FROM issue_public_link WHERE issue_id=$1 AND workspace_id=$2`, issue.ID, issue.WorkspaceID).Scan(&link.URL, &link.ExpiresAt)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type sharedComment struct {
	ID      string
	Parent  string
	Author  string
	Body    string
	Replies []*sharedComment
}

// Public Markdown renders without external resources, link targets or raw HTML.
func shareMarkdown(body string) (template.HTML, error) {
	source := []byte(body)
	md := goldmark.New()
	doc := md.Parser().Parse(text.NewReader(source))
	var strip []ast.Node
	_ = ast.Walk(doc, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if enter {
			switch n.(type) {
			case *ast.Link, *ast.Image, *ast.AutoLink:
				strip = append(strip, n)
			}
		}
		return ast.WalkContinue, nil
	})
	for _, n := range strip {
		parent := n.Parent()
		for n.FirstChild() != nil {
			c := n.FirstChild()
			n.RemoveChild(n, c)
			parent.InsertBefore(parent, n, c)
		}
		if a, ok := n.(*ast.AutoLink); ok {
			parent.InsertBefore(parent, n, ast.NewString(a.Label(source)))
		}
		parent.RemoveChild(parent, n)
	}
	var buf bytes.Buffer
	err := md.Renderer().Render(&buf, source, doc)
	return template.HTML(buf.String()), err
}

var publicIssueHTML = template.Must(template.New("page").Funcs(template.FuncMap{"md": shareMarkdown}).Parse(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Title}}</title>
<style>body{font:1rem/1.55 system-ui,sans-serif;max-width:46rem;margin:auto;padding:2rem 1rem;color:#242628;overflow-wrap:anywhere}h1{line-height:1.2}article{border-top:1px solid #ddd;padding:1rem 0}article article{margin-inline-start:min(3vw,1.3rem)}pre{overflow:auto}article p{margin:.4em 0}</style></head>
<body><main><h1>{{.Title}}</h1>{{md .Description}}{{range .Comments}}{{template "comment" .}}{{end}}</main></body></html>
{{define "comment"}}<article><strong>{{.Author}}</strong>{{md .Body}}{{range .Replies}}{{template "comment" .}}{{end}}</article>{{end}}`))

func (h *Handler) publicIssuePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	raw, ok := strings.CutPrefix(r.URL.Path, "/s/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	token, err := util.ParseUUID(raw)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var page struct {
		Title, Description string
		Comments           []*sharedComment
	}
	var comments []byte
	err = h.DB.QueryRow(r.Context(), `SELECT i.title,COALESCE(i.description,''),(
 SELECT COALESCE(json_agg(json_build_object('ID',c.id,'Parent',c.parent_id,'Author',COALESCE(u.name,a.name,'—'),'Body',c.content) ORDER BY c.created_at,c.id),'[]')
 FROM comment c LEFT JOIN "user" u ON c.author_type='member' AND u.id=c.author_id
 LEFT JOIN agent a ON c.author_type='agent' AND a.id=c.author_id AND a.workspace_id=c.workspace_id
 WHERE c.workspace_id=i.workspace_id AND c.issue_id=i.id AND c.type='comment' AND c.deleted_at IS NULL
 )`+shareEligibleIssue+` AND EXISTS (SELECT 1 FROM issue_public_link s WHERE s.token=$1 AND s.origin=$2 AND s.issue_id=i.id AND s.workspace_id=i.workspace_id AND s.project_id IS NOT DISTINCT FROM i.project_id AND s.expires_at>now() AND s.lease_until>now())`, token, "https://"+r.Host).Scan(&page.Title, &page.Description, &comments)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	var items []*sharedComment
	if err != nil || json.Unmarshal(comments, &items) != nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	byID := map[string]*sharedComment{}
	for _, c := range items {
		if parent := byID[c.Parent]; parent != nil {
			parent.Replies = append(parent.Replies, c)
		} else {
			page.Comments = append(page.Comments, c)
		}
		byID[c.ID] = c
	}
	var html bytes.Buffer
	if err := publicIssueHTML.Execute(&html, page); err != nil {
		http.Error(w, "Unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = html.WriteTo(w)
}
