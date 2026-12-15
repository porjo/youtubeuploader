/*
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package youtubeuploader

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pkg/browser"
	"golang.org/x/oauth2"
)

const (
	missingClientSecretsMessage = `
Please configure OAuth 2.0

To make this sample run, you need to populate the client_secrets.json file
found at:

   %v

with information from the {{ Google Cloud Console }}
{{ https://cloud.google.com/console }}

For more information about the client_secrets.json file format, please visit:
https://developers.google.com/api-client-library/python/guide/aaa_client_secrets`

	callbackTimeout = 120 * time.Second
)

var (
	clientSecretsFile = flag.String("secrets", "client_secrets.json", "Client Secrets configuration")
	cache             = flag.String("cache", "request.token", "token cache file")
)

// CallbackStatus is returned from the oauth2 callback
type CallbackStatus struct {
	code  string
	state string
	err   error
}

// Cache specifies the methods that implement a Token cache.
type Cache interface {
	Token() (*oauth2.Token, error)
	PutToken(*oauth2.Token) error
}

// CacheFile implements Cache. Its value is the name of the file in which
// the Token is stored in JSON format.
type CacheFile string

// oAuthClientConfig is a data structure definition for the client_secrets.json file.
// The code unmarshals the JSON configuration file into this structure.
type oAuthClientConfig struct {
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret"`
	RedirectURIs []string `json:"redirect_uris"`
	AuthURI      string   `json:"auth_uri"`
	TokenURI     string   `json:"token_uri"`
}

// oAuthRootConfig is a root-level configuration object.
type oAuthRootConfig struct {
	Installed oAuthClientConfig `json:"installed"`
	Web       oAuthClientConfig `json:"web"`
}

// readConfig reads the configuration from clientSecretsFile.
// It returns an oauth configuration object for use with the Google API client.
func readConfig(scopes []string) (*oauth2.Config, error) {

	// Read the secrets file
	data, err := os.ReadFile(*clientSecretsFile)
	if err != nil {
		// fallback to reading from OS specific default config dir
		if errors.Is(err, fs.ErrNotExist) {
			confDir, err := os.UserConfigDir()
			if err != nil {
				return nil, err
			}
			fullPath := filepath.Join(confDir, "youtubeuploader", "client_secrets.json")
			// TODO debug log
			//logger.Debugf("Reading client secrets from %q\n", fullPath)
			data, err = os.ReadFile(fullPath)
			if err != nil {
				return nil, fmt.Errorf(missingClientSecretsMessage, fullPath)
			}
		} else {
			pwd, _ := os.Getwd()
			fullPath := filepath.Join(pwd, *clientSecretsFile)
			return nil, fmt.Errorf(missingClientSecretsMessage, fullPath)
		}
	}

	cfg1 := new(oAuthRootConfig)
	err = json.Unmarshal(data, &cfg1)
	if err != nil {
		return nil, err
	}

	var oCfg *oauth2.Config

	var cfg2 oAuthClientConfig
	if cfg1.Web.ClientID != "" {
		cfg2 = cfg1.Web
	} else if cfg1.Installed.ClientID != "" {
		cfg2 = cfg1.Installed
	} else {
		return nil, errors.New("client secrets file format not recognised")
	}

	redirURL := ""
	if len(cfg2.RedirectURIs) > 0 {
		redirURL = cfg2.RedirectURIs[0]
	} else {
		fmt.Printf("Redirect URL could not be found. Using default: http://localhost:8080/oauth2callback\n")
		redirURL = "http://localhost:8080/oauth2callback"
	}

	oCfg = &oauth2.Config{
		ClientID:     cfg2.ClientID,
		ClientSecret: cfg2.ClientSecret,
		Scopes:       scopes,
		Endpoint: oauth2.Endpoint{
			AuthURL:  cfg2.AuthURI,
			TokenURL: cfg2.TokenURI,
		},
		RedirectURL: redirURL,
	}
	return oCfg, nil
}

// startCallbackWebServer starts a web server that listens on http://localhost:8080.
// The webserver waits for an oauth code in the three-legged auth flow.
func startCallbackWebServer(ctx context.Context, oAuthPort int, callbackPath string) (chan CallbackStatus, error) {
	callbackCh := make(chan CallbackStatus, 1)

	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", oAuthPort))
	if err != nil {
		return nil, err
	}

	var srv http.Server
	done := make(chan struct{})
	var shutdownOnce sync.Once
	shutdown := func() {
		shutdownOnce.Do(func() {
			close(done)
			go func() {
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := srv.Shutdown(shutdownCtx); err != nil {
					log.Printf("Callback server shutdown error: %s\n", err)
				}
				_ = listener.Close()
			}()
		})
	}

	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if callbackPath != "" && r.URL.Path != callbackPath {
			http.NotFound(w, r)
			return
		}
		code := r.FormValue("code")
		state := r.FormValue("state")
		if code == "" || state == "" {
			http.Error(w, "missing code or state", http.StatusBadRequest)
			return
		}
		cbs := CallbackStatus{code: code, state: state}
		fmt.Fprintf(w, "Received code: %v\r\nYou can now safely close this browser window.", cbs.code)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case callbackCh <- cbs:
		default:
		}
		shutdown()
	})

	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			log.Printf("callback server error: %s", err)
		}
	}()

	// shutdown server on context timeout or cancellation
	go func() {
		timer := time.NewTimer(callbackTimeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			log.Printf("Timed out waiting for request to callback server: http://localhost:%d\n", oAuthPort)
			select {
			case callbackCh <- CallbackStatus{err: fmt.Errorf("timed out waiting for OAuth callback on http://localhost:%d", oAuthPort)}:
			default:
			}
			shutdown()
		case <-done:
		case <-ctx.Done():
			select {
			case callbackCh <- CallbackStatus{err: ctx.Err()}:
			default:
			}
			shutdown()
		}
	}()

	return callbackCh, nil
}

// cachingTokenSource wraps an oauth2.TokenSource and persists refreshed tokens to a Cache.
type cachingTokenSource struct {
	base      oauth2.TokenSource
	cache     Cache
	mu        sync.Mutex
	lastToken *oauth2.Token
}

func (s *cachingTokenSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	token, err := s.base.Token()
	if err != nil {
		return nil, err
	}

	if s.lastToken == nil || s.lastToken.AccessToken != token.AccessToken {
		if err := s.cache.PutToken(token); err != nil {
			log.Printf("Warning: failed to cache refreshed token: %v", err)
		}
		s.lastToken = token
	}

	return token, nil
}

// BuildOAuthHTTPClient takes the user through the three-legged OAuth flow.
// It opens a browser in the native OS or outputs a URL, then blocks until
// the redirect completes to the /oauth2callback URI.
// It returns an instance of an HTTP client that can be passed to the
// constructor of the YouTube client.
func BuildOAuthHTTPClient(ctx context.Context, scopes []string, oAuthPort int) (*http.Client, error) {
	config, err := readConfig(scopes)
	if err != nil {
		msg := fmt.Sprintf("Cannot read configuration file: %v", err)
		return nil, errors.New(msg)
	}

	// Check if supplied token cache file exists
	// fallback to reading from OS specific default config dir
	_, err = os.Stat(*cache)
	if err != nil && errors.Is(err, fs.ErrNotExist) {
		confDir, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		cachePath := filepath.Join(confDir, "youtubeuploader", "request.token")
		_, err = os.Stat(cachePath)
		if err == nil {
			*cache = cachePath
		}
	}

	// Try to read the token from the cache file.
	// If an error occurs, do the three-legged OAuth flow because
	// the token is invalid or doesn't exist.
	tokenCache := CacheFile(*cache)
	token, err := tokenCache.Token()
	if err == nil {
		// Validate the token by attempting a refresh if it's expired
		tokenSource := config.TokenSource(ctx, token)
		newToken, err := tokenSource.Token()
		if err != nil {
			if IsInvalidGrant(err) {
				log.Printf("Cached token is invalid (refresh token revoked or expired), re-authenticating...")
			} else {
				return nil, fmt.Errorf("error refreshing token: %w", err)
			}
		} else {
			// Token is valid, save if refreshed and return client
			if newToken.AccessToken != token.AccessToken {
				if err := tokenCache.PutToken(newToken); err != nil {
					log.Printf("Warning: failed to cache refreshed token: %v", err)
				}
			}
			src := &cachingTokenSource{
				base:      config.TokenSource(ctx, newToken),
				cache:     tokenCache,
				lastToken: newToken,
			}
			return oauth2.NewClient(ctx, src), nil
		}
	}

	// You must always provide a non-zero string and validate that it matches
	// the state query parameter on your redirect callback
	randBytes := make([]byte, 32)
	if _, err := rand.Read(randBytes); err != nil {
		return nil, fmt.Errorf("error generating OAuth state: %w", err)
	}
	randState := "st" + hex.EncodeToString(randBytes)

	callbackPath := "/oauth2callback"
	if u, err := url.Parse(config.RedirectURL); err == nil && u.Path != "" {
		callbackPath = u.Path
	}

	// Start web server.
	// This is how this program receives the authorization code
	// when the browser redirects.
	callbackCh, err := startCallbackWebServer(ctx, oAuthPort, callbackPath)
	if err != nil {
		return nil, err
	}

	authURL := config.AuthCodeURL(randState, oauth2.AccessTypeOffline, oauth2.ApprovalForce)

	var cbs CallbackStatus

	err = browser.OpenURL(authURL)
	if err != nil {
		fmt.Printf("Error opening URL: %s\n\n", err)
		fmt.Printf("Visit the URL below to get a code. This program will pause until the site is visited.\n\n%s\n", authURL)
	} else {
		fmt.Println("Your browser has been opened to an authorization URL.",
			" This program will resume once authorization has been provided.")
	}

	// Wait for the web server to get the code.
	cbs = <-callbackCh

	if cbs.err != nil {
		return nil, cbs.err
	}
	if cbs.state != randState {
		return nil, fmt.Errorf("expecting state %q, received state %q", randState, cbs.state)
	}

	token, err = config.Exchange(ctx, cbs.code)
	if err != nil {
		return nil, err
	}
	err = tokenCache.PutToken(token)
	if err != nil {
		return nil, err
	}

	src := &cachingTokenSource{
		base:      config.TokenSource(ctx, token),
		cache:     tokenCache,
		lastToken: token,
	}
	return oauth2.NewClient(ctx, src), nil
}

// Token retreives the token from the token cache
func (f CacheFile) Token() (*oauth2.Token, error) {
	file, err := os.Open(string(f))
	if err != nil {
		return nil, fmt.Errorf("CacheFile.Token: %w", err)
	}
	defer file.Close()
	tok := &oauth2.Token{}
	if err := json.NewDecoder(file).Decode(tok); err != nil {
		return nil, fmt.Errorf("CacheFile.Token: %w", err)
	}
	return tok, nil
}

// IsInvalidGrant checks if the error is an OAuth2 "invalid_grant" error,
// which indicates the refresh token has been revoked or expired.
func IsInvalidGrant(err error) bool {
	if err == nil {
		return false
	}
	var retrieveErr *oauth2.RetrieveError
	if errors.As(err, &retrieveErr) {
		return retrieveErr.ErrorCode == "invalid_grant"
	}
	return strings.Contains(err.Error(), "invalid_grant")
}

// PutToken stores the token in the token cache
func (f CacheFile) PutToken(tok *oauth2.Token) error {
	dir := filepath.Dir(string(f))
	base := filepath.Base(string(f))
	tmp, err := os.CreateTemp(dir, base+".tmp-*")
	if err != nil {
		return fmt.Errorf("CacheFile.PutToken: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if err := tmp.Chmod(0600); err != nil {
		cleanup()
		return fmt.Errorf("CacheFile.PutToken: %w", err)
	}
	if err := json.NewEncoder(tmp).Encode(tok); err != nil {
		cleanup()
		return fmt.Errorf("CacheFile.PutToken: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("CacheFile.PutToken: %w", err)
	}
	if err := os.Rename(tmpName, string(f)); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("CacheFile.PutToken: %w", err)
	}
	return nil
}
