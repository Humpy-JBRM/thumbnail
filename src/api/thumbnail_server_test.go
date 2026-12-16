package api

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"thumbnailer/src/data"

	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
)

// newServerRouter returns a router with the thumbnail server routes, serving
// from a fresh folder inside a fresh parent (so escapes can be detected).
func newServerRouter(t *testing.T) (*gin.Engine, string, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	parent := t.TempDir()
	root := filepath.Join(parent, "thumbnails")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	viper.Set(data.CONF_SERVER_ENABLED, true)
	viper.Set(data.CONF_SERVER_PATH, root)
	t.Cleanup(func() {
		viper.Set(data.CONF_SERVER_ENABLED, false)
		viper.Set(data.CONF_SERVER_PATH, "")
	})
	router := gin.New()
	AddThumbnailRoutes(router)
	return router, root, parent
}

func do(router *gin.Engine, method, target string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(method, target, nil))
	return recorder
}

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("thumb"), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteRemovesThumbnail(t *testing.T) {
	router, root, _ := newServerRouter(t)
	writeFile(t, filepath.Join(root, "abc123"))

	response := do(router, http.MethodDelete, "/thumbnail/abc123")

	if response.Code != http.StatusNoContent {
		t.Fatalf("DELETE: got %d, want %d", response.Code, http.StatusNoContent)
	}
	if _, err := os.Stat(filepath.Join(root, "abc123")); !os.IsNotExist(err) {
		t.Fatalf("thumbnail still exists after DELETE (stat err: %v)", err)
	}
	if code := do(router, http.MethodGet, "/thumbnail/abc123").Code; code != http.StatusNotFound {
		t.Fatalf("GET after DELETE: got %d, want %d", code, http.StatusNotFound)
	}
}

func TestDeleteMissingThumbnailIs404(t *testing.T) {
	router, _, _ := newServerRouter(t)

	if code := do(router, http.MethodDelete, "/thumbnail/nothere").Code; code != http.StatusNotFound {
		t.Fatalf("got %d, want %d", code, http.StatusNotFound)
	}
}

func TestDeleteLeavesOtherThumbnails(t *testing.T) {
	router, root, _ := newServerRouter(t)
	writeFile(t, filepath.Join(root, "keep"))
	writeFile(t, filepath.Join(root, "drop"))

	do(router, http.MethodDelete, "/thumbnail/drop")

	if _, err := os.Stat(filepath.Join(root, "keep")); err != nil {
		t.Fatalf("other thumbnail was removed: %v", err)
	}
}

func TestDeleteRejectsInvalidIds(t *testing.T) {
	router, root, parent := newServerRouter(t)
	writeFile(t, filepath.Join(parent, "outside"))
	writeFile(t, filepath.Join(root, ".hidden"))

	for _, id := range []string{"..", ".", ".hidden", "a%20b", "%2E%2E"} {
		if code := do(router, http.MethodDelete, "/thumbnail/"+id).Code; code != http.StatusBadRequest {
			t.Errorf("DELETE %q: got %d, want %d", id, code, http.StatusBadRequest)
		}
	}
	for _, path := range []string{filepath.Join(parent, "outside"), filepath.Join(root, ".hidden"), root} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s was removed: %v", path, err)
		}
	}
}

func TestDeleteOfFolderIsRefused(t *testing.T) {
	router, root, _ := newServerRouter(t)
	if err := os.Mkdir(filepath.Join(root, "sub"), 0755); err != nil {
		t.Fatal(err)
	}

	if code := do(router, http.MethodDelete, "/thumbnail/sub").Code; code != http.StatusNotFound {
		t.Fatalf("got %d, want %d", code, http.StatusNotFound)
	}
	if _, err := os.Stat(filepath.Join(root, "sub")); err != nil {
		t.Fatalf("folder was removed: %v", err)
	}
}

func TestGetServesThumbnail(t *testing.T) {
	router, root, _ := newServerRouter(t)
	writeFile(t, filepath.Join(root, "abc-1_2.png"))

	response := do(router, http.MethodGet, "/thumbnail/abc-1_2.png")

	if response.Code != http.StatusOK || response.Body.String() != "thumb" {
		t.Fatalf("got %d %q, want 200 \"thumb\"", response.Code, response.Body.String())
	}
}

func TestGetRejectsInvalidIds(t *testing.T) {
	router, _, parent := newServerRouter(t)
	writeFile(t, filepath.Join(parent, "outside"))

	for _, id := range []string{"..", ".", "%2E%2E"} {
		if code := do(router, http.MethodGet, "/thumbnail/"+id).Code; code != http.StatusBadRequest {
			t.Errorf("GET %q: got %d, want %d", id, code, http.StatusBadRequest)
		}
	}
}

func TestSaveRejectsPathEscape(t *testing.T) {
	_, root, parent := newServerRouter(t)
	thumbnail := &data.ThumbnailImpl{Content: []byte("thumb")}

	for _, id := range []string{"../escape", "sub/dir", "..", ""} {
		if err := saveThumbnail(id, thumbnail); err == nil {
			t.Errorf("saveThumbnail(%q): want an error", id)
		}
	}
	if _, err := os.Stat(filepath.Join(parent, "escape")); !os.IsNotExist(err) {
		t.Fatalf("a file was written outside the thumbnail folder")
	}
	if _, err := os.Stat(filepath.Join(root, "sub")); !os.IsNotExist(err) {
		t.Fatalf("a sub-folder was created in the thumbnail folder")
	}
}

func TestPostWithInvalidIdIs400(t *testing.T) {
	router, _, parent := newServerRouter(t)
	router.POST("/api/thumbnail", HandleThumbnail)
	var img bytes.Buffer
	picture := image.NewRGBA(image.Rect(0, 0, 4, 4))
	picture.Set(1, 1, color.White)
	if err := png.Encode(&img, picture); err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("id", "../escape")
	part, _ := form.CreateFormFile("file", "tiny.png")
	_, _ = part.Write(img.Bytes())
	_ = form.Close()
	request := httptest.NewRequest(http.MethodPost, "/api/thumbnail", &body)
	request.Header.Set("Content-Type", form.FormDataContentType())
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want %d", recorder.Code, http.StatusBadRequest)
	}
	if _, err := os.Stat(filepath.Join(parent, "escape")); !os.IsNotExist(err) {
		t.Fatalf("a file was written outside the thumbnail folder")
	}
}

func TestValidThumbnailId(t *testing.T) {
	for _, id := range []string{"12345", "abc-1_2.png", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"} {
		if !validThumbnailId(id) {
			t.Errorf("validThumbnailId(%q) = false, want true", id)
		}
	}
	for _, id := range []string{"", ".", "..", ".hidden", "a/b", "a\\b", "a b", "../x", string(make([]byte, 300))} {
		if validThumbnailId(id) {
			t.Errorf("validThumbnailId(%q) = true, want false", id)
		}
	}
}
