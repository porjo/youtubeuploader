package test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	yt "github.com/porjo/youtubeuploader"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"
)

func newTestYouTubeService(t *testing.T, handler http.Handler) *youtube.Service {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	service, err := youtube.NewService(
		context.Background(),
		option.WithEndpoint(srv.URL+"/"),
		option.WithHTTPClient(srv.Client()),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("youtube.NewService failed: %v", err)
	}
	return service
}

func TestAddVideoToPlaylistStopsPagingAfterMatch(t *testing.T) {
	listCalls := 0
	service := newTestYouTubeService(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/playlists"):
			listCalls++
			if r.URL.Query().Get("pageToken") == "next" {
				fmt.Fprint(w, `{"items":[]}`)
				return
			}
			fmt.Fprint(w, `{"items":[{"id":"target","snippet":{"title":"Target"}}],"nextPageToken":"next"}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/playlistItems"):
			fmt.Fprint(w, `{"id":"item1"}`)
		default:
			http.NotFound(w, r)
		}
	}))

	plx := &yt.Playlistx{Id: "target"}
	if err := plx.AddVideoToPlaylist(service, "video1"); err != nil {
		t.Fatalf("AddVideoToPlaylist failed: %v", err)
	}
	if listCalls != 1 {
		t.Errorf("playlists.list called %d times, want 1", listCalls)
	}
}

func TestAddVideoToPlaylistCreatesMissingPlaylist(t *testing.T) {
	createdPlaylist := false
	insertedItem := false
	service := newTestYouTubeService(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/playlists"):
			fmt.Fprint(w, `{"items":[]}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/playlists"):
			createdPlaylist = true
			fmt.Fprint(w, `{"id":"new-id","snippet":{"title":"My Playlist"},"status":{"privacyStatus":"private"}}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/playlistItems"):
			insertedItem = true
			fmt.Fprint(w, `{"id":"item1"}`)
		default:
			http.NotFound(w, r)
		}
	}))

	plx := &yt.Playlistx{Title: "My Playlist", PrivacyStatus: "private"}
	if err := plx.AddVideoToPlaylist(service, "video1"); err != nil {
		t.Fatalf("AddVideoToPlaylist failed: %v", err)
	}
	if !createdPlaylist {
		t.Error("expected playlist to be created")
	}
	if !insertedItem {
		t.Error("expected video to be inserted into playlist")
	}
}
