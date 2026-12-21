package test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	yt "github.com/porjo/youtubeuploader"
)

func writeMetaJSON(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "meta.json")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadVideoMetaBooleans(t *testing.T) {
	tests := []struct {
		name           string
		metaJSON       string
		wantEmbeddable bool
		wantStats      bool
	}{
		{name: "no metadata", wantEmbeddable: true, wantStats: true},
		{name: "omitted fields", metaJSON: `{"title":"test"}`, wantEmbeddable: true, wantStats: true},
		{name: "explicit false", metaJSON: `{"embeddable":false,"publicStatsViewable":false}`, wantEmbeddable: false, wantStats: false},
		{name: "explicit true", metaJSON: `{"embeddable":true,"publicStatsViewable":true}`, wantEmbeddable: true, wantStats: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := yt.Config{Privacy: "private"}
			if tt.metaJSON != "" {
				config.MetaJSON = writeMetaJSON(t, tt.metaJSON)
			}

			_, video, err := yt.LoadVideoMeta(config)
			if err != nil {
				t.Fatal(err)
			}
			if video.Status.Embeddable != tt.wantEmbeddable {
				t.Errorf("Embeddable = %v, want %v", video.Status.Embeddable, tt.wantEmbeddable)
			}
			if video.Status.PublicStatsViewable != tt.wantStats {
				t.Errorf("PublicStatsViewable = %v, want %v", video.Status.PublicStatsViewable, tt.wantStats)
			}
			if !slices.Contains(video.Status.ForceSendFields, "Embeddable") {
				t.Error("ForceSendFields missing Embeddable")
			}
			if !slices.Contains(video.Status.ForceSendFields, "PublicStatsViewable") {
				t.Error("ForceSendFields missing PublicStatsViewable")
			}
		})
	}
}

func TestLoadVideoMetaPublishAtUsesDefaultPrivacy(t *testing.T) {
	publishAt := time.Now().UTC().Add(48 * time.Hour).Format("2006-01-02T15:04:05-07:00")
	config := yt.Config{
		Privacy:  "private",
		MetaJSON: writeMetaJSON(t, fmt.Sprintf(`{"publishAt":%q}`, publishAt)),
	}

	_, video, err := yt.LoadVideoMeta(config)
	if err != nil {
		t.Fatal(err)
	}
	if video.Status.PrivacyStatus != "private" {
		t.Errorf("PrivacyStatus = %q, want %q", video.Status.PrivacyStatus, "private")
	}
	if video.Status.PublishAt == "" {
		t.Error("PublishAt was not set even though effective privacy is private")
	}
}

func TestLoadVideoMetaPublishAtInPastPublishesNow(t *testing.T) {
	publishAt := time.Now().UTC().Add(-1 * time.Hour).Format("2006-01-02T15:04:05-07:00")
	config := yt.Config{
		Privacy:  "private",
		MetaJSON: writeMetaJSON(t, fmt.Sprintf(`{"publishAt":%q}`, publishAt)),
	}

	_, video, err := yt.LoadVideoMeta(config)
	if err != nil {
		t.Fatal(err)
	}
	if video.Status.PublishAt == "" {
		t.Error("PublishAt was dropped for a past time, so the video would stay private instead of publishing now")
	}
}

func TestLoadVideoMetaPublishAtRequiresPrivate(t *testing.T) {
	publishAt := time.Now().UTC().Add(48 * time.Hour).Format("2006-01-02T15:04:05-07:00")
	config := yt.Config{
		Privacy:  "private",
		MetaJSON: writeMetaJSON(t, fmt.Sprintf(`{"privacyStatus":"public","publishAt":%q}`, publishAt)),
	}

	_, video, err := yt.LoadVideoMeta(config)
	if err != nil {
		t.Fatal(err)
	}
	if video.Status.PublishAt != "" {
		t.Errorf("PublishAt = %q, want empty for public video", video.Status.PublishAt)
	}
}

func TestLoadVideoMetaTagsTrimmed(t *testing.T) {
	_, video, err := yt.LoadVideoMeta(yt.Config{Tags: " tag1 , tag2, ,tag3 "})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"tag1", "tag2", "tag3"}
	if !slices.Equal(video.Snippet.Tags, want) {
		t.Errorf("Tags = %q, want %q", video.Snippet.Tags, want)
	}
}

func TestLoadVideoMetaRecordingDate(t *testing.T) {
	recordingDate := yt.Date{Time: time.Date(2024, 11, 23, 10, 30, 0, 0, time.UTC)}
	_, video, err := yt.LoadVideoMeta(yt.Config{RecordingDate: recordingDate})
	if err != nil {
		t.Fatal(err)
	}
	want := "2024-11-23T10:30:00.000Z"
	if video.RecordingDetails.RecordingDate != want {
		t.Errorf("RecordingDate = %q, want %q", video.RecordingDetails.RecordingDate, want)
	}
}

func TestDateParsing(t *testing.T) {
	var dateOnly yt.Date
	if err := dateOnly.Set("2024-11-23"); err != nil {
		t.Fatalf("Set date failed: %v", err)
	}
	if got := dateOnly.Time.Format("2006-01-02"); got != "2024-11-23" {
		t.Errorf("dateOnly = %q, want %q", got, "2024-11-23")
	}

	var dateTime yt.Date
	if err := json.Unmarshal([]byte(`"2024-11-23T12:34:56+02:00"`), &dateTime); err != nil {
		t.Fatalf("Unmarshal datetime failed: %v", err)
	}
	want, err := time.Parse(time.RFC3339, "2024-11-23T12:34:56+02:00")
	if err != nil {
		t.Fatal(err)
	}
	if !dateTime.Time.Equal(want) {
		t.Errorf("dateTime = %s, want %s", dateTime.Time, want)
	}

	var jsonDate yt.Date
	if err := json.Unmarshal([]byte(`"2024-11-23"`), &jsonDate); err != nil {
		t.Fatalf("Unmarshal date failed: %v", err)
	}
	if got := jsonDate.Time.Format("2006-01-02"); got != "2024-11-23" {
		t.Errorf("jsonDate = %q, want %q", got, "2024-11-23")
	}
}

func TestOpenLocalFile(t *testing.T) {
	content := []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isomhello world")
	path := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}

	reader, size, err := yt.Open(path, yt.VIDEO)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer reader.Close()

	if size != int64(len(content)) {
		t.Errorf("size = %d, want %d", size, len(content))
	}
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if string(got) != string(content) {
		t.Errorf("content mismatch: got %q, want %q", got, content)
	}
}

func TestOpenURL(t *testing.T) {
	content := []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isomhello world")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(content)
	}))
	defer srv.Close()

	reader, size, err := yt.Open(srv.URL+"/video.mp4", yt.VIDEO)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer reader.Close()

	if size != int64(len(content)) {
		t.Errorf("size = %d, want %d", size, len(content))
	}
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if string(got) != string(content) {
		t.Errorf("content mismatch: got %q, want %q", got, content)
	}
}

func TestOpenURLNon2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	reader, _, err := yt.Open(srv.URL+"/missing.mp4", yt.VIDEO)
	if err == nil {
		t.Fatal("expected error for non-2xx response")
	}
	if reader != nil {
		t.Errorf("reader = %v, want nil", reader)
	}
}
