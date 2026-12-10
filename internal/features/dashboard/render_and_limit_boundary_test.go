package dashboard

import (
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDashboardEnforcesSnapshotCountBeforeReadingData(t *testing.T) {
	root := t.TempDir()
	at := time.Now().UTC()
	saveSynthetic(t, root, "snapshot-1.json", at, 1234, "")
	saveSynthetic(t, root, "snapshot-2.json", at.Add(time.Second), 1235, "")
	dir := filepath.Join(root, "production")
	if err := os.WriteFile(filepath.Join(dir, "unrelated.json"), []byte("not a snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	v, err := readWithFileLimit(t.Context(), root, "production", at, 2)
	if err != nil || v.Files != 2 || v.CompleteFiles != 2 || len(v.Quotes) != 1 ||
		v.Quotes[0].Price == nil || *v.Quotes[0].Price != 1235 {
		t.Fatalf("exact snapshot count failed or included unrelated data: %+v, %v", v, err)
	}
	saveSynthetic(t, root, "snapshot-3.json", at.Add(2*time.Second), 1236, "")
	v, err = readWithFileLimit(t.Context(), root, "production", at, 2)
	if err == nil || err.Error() != "対象ファイルが上限2件を超えています" ||
		v.Files != 0 || v.Bytes != 0 || len(v.Quotes) != 0 || len(v.Recent) != 0 {
		t.Fatalf("overflow returned a partial dashboard projection: %+v, %v", v, err)
	}
}

func TestDashboardRenderFailureDoesNotReturnPartialHTML(t *testing.T) {
	tmpl := template.Must(template.New("index.html").Parse("<p>synthetic-render-marker {{call .Environment}}</p>"))
	handler := handlerWithTemplate(18700, func(context.Context, string) (View, error) {
		return View{Environment: "test"}, nil
	}, nil, tmpl)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost:18700/", nil))
	if w.Code != http.StatusInternalServerError || strings.TrimSpace(w.Body.String()) != "画面を生成できません" ||
		strings.Contains(w.Body.String(), "synthetic-render-marker") {
		t.Fatalf("failed template exposed partial or private output: %d %q", w.Code, w.Body.String())
	}
}
