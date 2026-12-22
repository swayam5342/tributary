package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
)

// local allows the loopback address the test servers listen on, as an admin would allow
// a local ntfy.
var local = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}

// received is what a stand-in service got.
type received struct {
	mu       sync.Mutex
	requests []capture
}

type capture struct {
	path, query, contentType, title string
	body                            []byte
}

func (r *received) all() []capture {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]capture(nil), r.requests...)
}

// service starts a stand-in that answers every request with status.
func service(t *testing.T, status int) (*httptest.Server, *received) {
	t.Helper()
	got := &received{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got.mu.Lock()
		got.requests = append(got.requests, capture{path: r.URL.Path, query: r.URL.RawQuery, contentType: r.Header.Get("Content-Type"), title: r.Header.Get("Title"), body: body})
		got.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func TestCheckRefusesWhatItShould(t *testing.T) {
	s := NewSender([]string{"ntfy.lan"}, local)
	for raw, want := range map[string]error{
		"https://ntfy.sh/topic":                nil,
		"https://discord.com/api/webhooks/x":   nil,
		"http://ntfy.lan/topic":                nil,
		"http://127.0.0.1:8080/topic":          nil,
		"http://ntfy.sh/topic":                 ErrInvalidAddress,
		"ftp://ntfy.sh/topic":                  ErrInvalidAddress,
		"https:///topic":                       ErrInvalidAddress,
		"not a url":                            ErrInvalidAddress,
		"https://" + strings.Repeat("a", 2100): ErrInvalidAddress,
		"https://10.0.0.5/topic":               ErrBlockedAddress,
		"https://192.168.1.10/topic":           ErrBlockedAddress,
		"https://169.254.169.254/latest":       ErrBlockedAddress,
		"https://[::1]/topic":                  ErrBlockedAddress,
		"https://100.100.1.1/topic":            ErrBlockedAddress,
		"https://[::ffff:10.0.0.5]/topic":      ErrBlockedAddress,
	} {
		_, err := s.Check(raw)
		if !errors.Is(err, want) || (want == nil) != (err == nil) {
			t.Errorf("Check(%q) = %v, want %v", raw, err, want)
		}
	}
}

// A name is checked where it really resolves, so one that points at the server's own
// network is refused when the connection is made, before anything is sent.
func TestSendRefusesALocalAddressBehindAName(t *testing.T) {
	srv, got := service(t, http.StatusOK)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	s := NewSender(nil, nil)
	err := s.Send(context.Background(), KindJSON, "https://localhost:"+port+"/secret-topic", Message{Title: "t", Text: "x"})
	if !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("error = %v, want ErrBlockedAddress", err)
	}
	if len(got.all()) != 0 {
		t.Error("the local service was reached")
	}
}

func TestSendGoesToAHostAllowedByName(t *testing.T) {
	srv, got := service(t, http.StatusOK)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	s := NewSender([]string{"localhost"}, nil)
	if err := s.Send(context.Background(), KindNtfy, "http://localhost:"+port+"/topic", Message{Title: "t", Text: "x"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(got.all()) != 1 {
		t.Errorf("requests = %d, want 1", len(got.all()))
	}
}

func TestSendFormats(t *testing.T) {
	m := Message{Event: "account_unreachable", Title: "An account can't be reached", Text: "José's Drive can't be reached."}
	t.Run("ntfy", func(t *testing.T) {
		srv, got := service(t, http.StatusOK)
		if err := NewSender(nil, local).Send(context.Background(), KindNtfy, srv.URL+"/topic", m); err != nil {
			t.Fatalf("Send: %v", err)
		}
		c := got.all()[0]
		if string(c.body) != m.Text || !strings.HasPrefix(c.contentType, "text/plain") || c.title != m.Title || c.path != "/topic" {
			t.Errorf("got %+v", c)
		}
	})
	t.Run("discord", func(t *testing.T) {
		srv, got := service(t, http.StatusNoContent)
		if err := NewSender(nil, local).Send(context.Background(), KindDiscord, srv.URL+"/api/webhooks/1/x", m); err != nil {
			t.Fatalf("Send: %v", err)
		}
		var body struct {
			Content         string
			AllowedMentions struct{ Parse []string } `json:"allowed_mentions"`
		}
		c := got.all()[0]
		if err := json.Unmarshal(c.body, &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.Content != "**"+m.Title+"**\n"+m.Text {
			t.Errorf("content = %q", body.Content)
		}
		if body.AllowedMentions.Parse == nil || len(body.AllowedMentions.Parse) != 0 {
			t.Errorf("allowed_mentions = %s, want no mentions parsed", c.body)
		}
		if c.query != "wait=true" {
			t.Errorf("query = %q, want wait=true", c.query)
		}
	})
	t.Run("json", func(t *testing.T) {
		srv, got := service(t, http.StatusOK)
		if err := NewSender(nil, local).Send(context.Background(), KindJSON, srv.URL+"/hook", m); err != nil {
			t.Fatalf("Send: %v", err)
		}
		var body map[string]string
		if err := json.Unmarshal(got.all()[0].body, &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["event"] != m.Event || body["title"] != m.Title || body["message"] != m.Text {
			t.Errorf("body = %v", body)
		}
	})
}

// The address grants access to the service, so a failure must never repeat it.
func TestSendErrorsDontHoldTheAddress(t *testing.T) {
	refusing, _ := service(t, http.StatusNotFound)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	s := NewSender(nil, local)
	for name, address := range map[string]string{"refused": refusing.URL + "/secret-topic", "unreachable": closed.URL + "/secret-topic"} {
		err := s.Send(context.Background(), KindNtfy, address, Message{Title: "t", Text: "x"})
		var sendErr *SendError
		if !errors.As(err, &sendErr) {
			t.Fatalf("%s: error = %v, want a SendError", name, err)
		}
		if strings.Contains(err.Error(), "secret-topic") || strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("%s: error repeats the address: %v", name, err)
		}
	}
}

func TestSendDoesNotFollowRedirects(t *testing.T) {
	target, got := service(t, http.StatusOK)
	redirect := httptest.NewServer(http.RedirectHandler(target.URL+"/elsewhere", http.StatusFound))
	t.Cleanup(redirect.Close)
	err := NewSender(nil, local).Send(context.Background(), KindJSON, redirect.URL+"/hook", Message{Title: "t", Text: "x"})
	var sendErr *SendError
	if !errors.As(err, &sendErr) || sendErr.Status != http.StatusFound {
		t.Errorf("error = %v, want the redirect as a failure", err)
	}
	if len(got.all()) != 0 {
		t.Error("the redirect was followed")
	}
}

func TestTelegram(t *testing.T) {
	const path = "/bot123456:AAE_x-9/sendMessage"
	m := Message{Event: "file_problems", Title: "Files need a look", Text: "In *work*: 1 missing (a_b.txt)."}
	t.Run("sends the chat in the body", func(t *testing.T) {
		srv, got := service(t, http.StatusOK)
		if err := NewSender(nil, local).Send(context.Background(), KindTelegram, srv.URL+path+"?chat_id=-1001234", m); err != nil {
			t.Fatalf("Send: %v", err)
		}
		c := got.all()[0]
		var body map[string]string
		if err := json.Unmarshal(c.body, &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if c.path != path || c.query != "" || body["chat_id"] != "-1001234" || body["text"] != m.Title+"\n\n"+m.Text || body["parse_mode"] != "" {
			t.Errorf("got %+v, body %v", c, body)
		}
	})
	t.Run("refuses what isn't a bot's sendMessage", func(t *testing.T) {
		srv, got := service(t, http.StatusOK)
		for _, address := range []string{
			srv.URL + path,
			srv.URL + path + "?chat_id=",
			srv.URL + path + "?chat_id=1;drop",
			srv.URL + "/bot123456:AAE/getUpdates?chat_id=1",
			srv.URL + "/sendMessage?chat_id=1",
		} {
			if err := NewSender(nil, local).Send(context.Background(), KindTelegram, address, m); !errors.Is(err, ErrInvalidAddress) {
				t.Errorf("Send(%q) = %v, want ErrInvalidAddress", address, err)
			}
		}
		if len(got.all()) != 0 {
			t.Error("a bad address was sent to")
		}
	})
	// Telegram goes through the same guarded client, so a name pointing at the server's
	// own network is refused when it dials, and an address there is refused outright.
	t.Run("is held to the same network rules", func(t *testing.T) {
		srv, got := service(t, http.StatusOK)
		_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
		s := NewSender(nil, nil)
		for _, address := range []string{
			"https://localhost:" + port + path + "?chat_id=1",
			"https://10.0.0.5" + path + "?chat_id=1",
			"https://[::1]:" + port + path + "?chat_id=1",
			"http://api.telegram.org" + path + "?chat_id=1",
		} {
			err := s.Send(context.Background(), KindTelegram, address, m)
			if !errors.Is(err, ErrBlockedAddress) && !errors.Is(err, ErrInvalidAddress) {
				t.Errorf("Send(%q) = %v, want it refused", address, err)
			}
		}
		if len(got.all()) != 0 {
			t.Error("the local service was reached")
		}
	})
	t.Run("errors don't hold the token", func(t *testing.T) {
		srv, _ := service(t, http.StatusUnauthorized)
		err := NewSender(nil, local).Send(context.Background(), KindTelegram, srv.URL+path+"?chat_id=1", m)
		var sendErr *SendError
		if !errors.As(err, &sendErr) || sendErr.Status != http.StatusUnauthorized || strings.Contains(err.Error(), "AAE_x") {
			t.Errorf("error = %v", err)
		}
	})
}
