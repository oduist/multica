package handler

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestIssuePublicLink(t *testing.T) {
	project := dbfx.Project(t, "Shared discussion")
	id := dbfx.Issue(t, "Shared issue", testutil.Cols{"project_id": project, "description": "A **formatted** description with ![image](https://example.test/secret.jpg)"})
	req := func(method string) *testutil.Response {
		return testutil.Call(t, testHandler.IssuePublicLink, withURLParam(newRequest(method, "/api/issues/"+id+"/public-link", nil), "id", id))
	}
	// A test connector has a stable origin and never contacts the network.
	tunnel := &testHandler.shareTunnel
	tunnel.Lock()
	tunnel.origin = "https://fixture.trycloudflare.com"
	tunnel.done = make(chan struct{})
	tunnel.Unlock()
	t.Cleanup(func() { tunnel.Lock(); tunnel.origin = ""; tunnel.done = nil; tunnel.Unlock() })
	create := func() string { var res struct{ Link issueLink }; req("PUT").Want(200).JSON(&res); return res.Link.URL }
	read := func(url string, code int) string {
		return testutil.Call(t, testHandler.publicIssuePage, httptest.NewRequest("GET", url, nil)).Want(code).Body.String()
	}
	old := create()
	if create() != old {
		t.Fatal("repeated create changed link")
	}
	root := dbfx.Comment(t, id, "Example comment")
	dbfx.Comment(t, id, "A reply", testutil.Cols{"parent_id": root})
	dbfx.Comment(t, id, "Internal event", testutil.Cols{"type": "system"})
	deleted := dbfx.Comment(t, id, "removed")
	dbfx.Exec(t, "UPDATE comment SET deleted_at=now() WHERE id=$1", deleted)
	html := read(old, 200)
	for _, want := range []string{"<strong>formatted</strong>", "Example comment", "A reply", handlerTestName} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q", want)
		}
	}
	for _, hidden := range []string{"secret.jpg", "<img", "Internal event", "removed"} {
		if strings.Contains(html, hidden) {
			t.Fatalf("exposed %q", hidden)
		}
	}
	dbfx.Exec(t, "UPDATE issue SET description='Fresh text' WHERE id=$1", id)
	if !strings.Contains(read(old, 200), "Fresh text") {
		t.Fatal("stale description")
	}
	agentReq := withURLParam(newRequest("PUT", "/api/issues/"+id+"/public-link", nil), "id", id)
	agentReq.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, testHandler.IssuePublicLink, agentReq).Want(403)
	foreignReq := withURLParam(newRequest("PUT", "/api/issues/"+id+"/public-link", nil), "id", id)
	foreignReq.Header.Set("X-User-ID", "00000000-0000-4000-8000-000000000001")
	testutil.Call(t, testHandler.IssuePublicLink, foreignReq).Want(403)
	updateProjectAs(t, testUserID, project, map[string]any{"visibility": "private", "member_ids": []string{testUserID}}).Want(200)
	read(old, 404)
	req("PUT").Want(403)
	updateProjectAs(t, testUserID, project, map[string]any{"visibility": "workspace"}).Want(200)
	read(old, 404)
	moved := create()
	for _, destination := range []any{nil, project} {
		move := withURLParam(newRequest("PUT", "/api/issues/"+id, map[string]any{"project_id": destination}), "id", id)
		testutil.Call(t, testHandler.UpdateIssue, move).Want(200)
	}
	read(moved, 404)
	expired := create()
	dbfx.Exec(t, "UPDATE issue_public_link SET expires_at=now() WHERE issue_id=$1", id)
	read(expired, 404)
	last := create()
	req("DELETE").Want(204)
	read(last, 404)
}
