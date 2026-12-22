package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	maxURLLength = 2048
	sendTimeout  = 15 * time.Second
	// Discord and Telegram refuse a message longer than these.
	discordLimit  = 2000
	telegramLimit = 4096
)

// A Telegram address is a bot's sendMessage with the chat in the query. The token is
// in the path, so the address is as secret as any other.
var (
	telegramPath   = regexp.MustCompile(`^/bot[0-9]+:[A-Za-z0-9_-]+/sendMessage$`)
	telegramChatID = regexp.MustCompile(`^(-?[0-9]+|@[A-Za-z][A-Za-z0-9_]{4,})$`)
)

// telegramChat returns the chat a Telegram address sends to, or ErrInvalidAddress.
func telegramChat(u *url.URL) (string, error) {
	chat := u.Query().Get("chat_id")
	if !telegramPath.MatchString(u.Path) || !telegramChatID.MatchString(chat) {
		return "", ErrInvalidAddress
	}
	return chat, nil
}

// Errors the handler turns into stable codes.
var (
	ErrInvalidAddress = errors.New("invalid alert address")
	// ErrBlockedAddress means the address is on the server's own network, which only the
	// admin can allow.
	ErrBlockedAddress = errors.New("alert address is on a local network")
)

// SendError is a failed delivery. Status is the service's answer, or 0 if it couldn't be
// reached. It never holds the address, which is a secret.
type SendError struct {
	Status int
	reason string
}

func (e *SendError) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("send alert: the service answered %d", e.Status)
	}
	return "send alert: " + e.reason
}

// blockedNets are addresses that aren't the public internet but that netip doesn't call
// private: shared address space (where Tailscale lives), benchmarking, documentation,
// the reserved block, and NAT64, which can reach a private IPv4 address.
var blockedNets = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001:db8::/32"),
}

// Sender delivers alerts. It's the one place the server calls an address someone gave
// it, so security rule 11 applies: it refuses addresses on the server's own network, and
// checks the address it actually connects to, after DNS, so a name can't point somewhere
// else between a check and the call. The admin allows hosts on their own network, such as
// a local ntfy, with DEXTRO_ALERT_ALLOWED_HOSTS. A host allowed by name is trusted
// wherever it resolves. Plain http is only for allowed hosts, because anywhere else the
// address, which is a secret, would cross the internet readable.
type Sender struct {
	hosts   map[string]bool
	nets    []netip.Prefix
	guarded *http.Client
	open    *http.Client
	// pushService says which hosts a push device's address may name. Tests widen it.
	pushService func(host string) bool
}

// NewSender allows the named hosts and the addresses in nets as well as the public internet.
func NewSender(hosts []string, nets []netip.Prefix) *Sender {
	s := &Sender{hosts: map[string]bool{}, nets: nets, pushService: knownPushService}
	for _, host := range hosts {
		s.hosts[strings.ToLower(host)] = true
	}
	s.guarded = newClient(s.control)
	s.open = newClient(nil)
	return s
}

func newClient(control func(string, string, syscall.RawConn) error) *http.Client {
	dialer := &net.Dialer{Timeout: sendTimeout, Control: control}
	return &http.Client{
		Timeout: sendTimeout,
		Transport: &http.Transport{
			// No proxy from the environment, which would connect for us past the check.
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   sendTimeout,
			ResponseHeaderTimeout: sendTimeout,
			MaxIdleConns:          4,
			IdleConnTimeout:       time.Minute,
		},
		// A redirect could point anywhere, and no service here needs one.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// control runs on every connection the guarded client makes, with the address it
// resolved to.
func (s *Sender) control(_, address string, _ syscall.RawConn) error {
	addrPort, err := netip.ParseAddrPort(address)
	if err != nil {
		return ErrBlockedAddress
	}
	if !s.addressAllowed(addrPort.Addr()) {
		return ErrBlockedAddress
	}
	return nil
}

func (s *Sender) addressAllowed(ip netip.Addr) bool {
	ip = ip.Unmap()
	if slices.ContainsFunc(s.nets, func(p netip.Prefix) bool { return p.Contains(ip) }) {
		return true
	}
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !slices.ContainsFunc(blockedNets, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// allowedHost says whether the admin allowed a host, by name or by address.
func (s *Sender) allowedHost(host string) bool {
	if s.hosts[strings.ToLower(host)] {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && slices.ContainsFunc(s.nets, func(p netip.Prefix) bool { return p.Contains(ip.Unmap()) })
}

// Check reads an address someone wants alerts sent to. It can't know where a name will
// resolve, so the connection is checked again when an alert is sent.
func (s *Sender) Check(raw string) (*url.URL, error) {
	if len(raw) > maxURLLength {
		return nil, ErrInvalidAddress
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.Opaque != "" {
		return nil, ErrInvalidAddress
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !s.allowedHost(u.Hostname()) {
			return nil, ErrInvalidAddress
		}
	default:
		return nil, ErrInvalidAddress
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !s.addressAllowed(ip) && !s.allowedHost(u.Hostname()) {
		return nil, ErrBlockedAddress
	}
	u.Fragment = ""
	return u, nil
}

// Message is one alert.
type Message struct {
	// Event names what happened, for services that act on it. It's stable.
	Event string
	Title string
	Text  string
}

// Send delivers one alert to an address Check has accepted.
func (s *Sender) Send(ctx context.Context, kind Kind, raw string, m Message) error {
	u, err := s.Check(raw)
	if err != nil {
		return err
	}
	var chat string
	if kind == KindTelegram {
		if chat, err = telegramChat(u); err != nil {
			return err
		}
		// The chat goes in the body, so the query isn't sent twice.
		u.RawQuery = ""
	}
	if kind == KindDiscord {
		// Without wait, Discord can answer before saving and drop the message unseen.
		q := u.Query()
		q.Set("wait", "true")
		u.RawQuery = q.Encode()
	}
	body, contentType, err := encode(kind, m, chat)
	if err != nil {
		return err
	}
	headers := http.Header{"Content-Type": {contentType}}
	if kind == KindNtfy {
		// ntfy reads headers encoded this way, which keeps a name with accents intact.
		headers.Set("Title", mime.BEncoding.Encode("utf-8", oneLine(m.Title)))
		headers.Set("Tags", "warning")
	}
	return s.post(ctx, u, body, headers)
}

// post sends body to an address Check has accepted, through the guarded client unless
// the admin allowed its host by name.
func (s *Sender) post(ctx context.Context, u *url.URL, body []byte, headers http.Header) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return ErrInvalidAddress
	}
	req.Header = headers
	req.Header.Set("User-Agent", "Tributary")
	client := s.guarded
	if s.allowedHost(u.Hostname()) {
		client = s.open
	}
	resp, err := client.Do(req)
	if err != nil {
		return plainError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &SendError{Status: resp.StatusCode}
	}
	return nil
}

// plainError keeps the reason a request failed without the address, which Go puts in
// every client error and which grants access to the service.
func plainError(err error) error {
	if errors.Is(err, ErrBlockedAddress) {
		return ErrBlockedAddress
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return &SendError{reason: "the service didn't answer in time"}
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return &SendError{reason: "the service's name couldn't be found"}
	}
	return &SendError{reason: "the service couldn't be reached"}
}

// encode writes m the way each service expects. chat is only for Telegram.
func encode(kind Kind, m Message, chat string) ([]byte, string, error) {
	switch kind {
	case KindNtfy:
		return []byte(m.Text), "text/plain; charset=utf-8", nil
	case KindDiscord:
		content := "**" + oneLine(m.Title) + "**\n" + m.Text
		if runes := []rune(content); len(runes) > discordLimit {
			content = string(runes[:discordLimit-1]) + "…"
		}
		// No mentions, so a file or key named after someone doesn't ping them.
		body, err := json.Marshal(map[string]any{"content": content, "allowed_mentions": map[string]any{"parse": []string{}}})
		return body, "application/json", err
	case KindTelegram:
		// Plain text, with no parse mode, so a file name can't be read as markup.
		text := oneLine(m.Title) + "\n\n" + m.Text
		if runes := []rune(text); len(runes) > telegramLimit {
			text = string(runes[:telegramLimit-1]) + "…"
		}
		body, err := json.Marshal(map[string]string{"chat_id": chat, "text": text})
		return body, "application/json", err
	case KindJSON:
		body, err := json.Marshal(map[string]string{"event": m.Event, "title": m.Title, "message": m.Text})
		return body, "application/json", err
	}
	return nil, "", ErrInvalidAddress
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
