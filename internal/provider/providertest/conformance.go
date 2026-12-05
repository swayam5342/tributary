// Package providertest holds the tests every provider must pass, and a fake
// provider for testing the code above that interface.
package providertest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/swayam5342/tributary/internal/provider"
)

// ListPageSize is the page size providers must be configured with for Run, so
// that a handful of objects spans several pages.
const ListPageSize = 2

// largeBody is bigger than any adapter's upload chunk, so it takes several.
const largeBody = 40 << 20

// Run checks that a provider behaves as the provider.Provider contract says. The
// provider must start empty and page listings at ListPageSize.
// SharedPrefix starts the name of every file this suite shares. An adapter's own test can
// use it to prove that nothing else had its permissions touched.
const SharedPrefix = "public-link-"

func Run(t *testing.T, p provider.Provider) {
	t.Helper()
	ctx := context.Background()

	put := func(t *testing.T, name, body string) provider.Object {
		t.Helper()
		object, err := p.Put(ctx, provider.Upload{Name: name, ContentType: "text/plain", Body: strings.NewReader(body)})
		if err != nil {
			t.Fatalf("Put(%q): %v", name, err)
		}
		t.Cleanup(func() { _ = p.Delete(ctx, object.ID) })
		return object
	}
	read := func(t *testing.T, id string) string {
		t.Helper()
		reader, err := p.Get(ctx, id, nil)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		defer func() { _ = reader.Close() }()
		body, err := io.ReadAll(reader)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		return string(body)
	}
	// listAll leaves folders out, because most of these tests are about files.
	listAll := func(t *testing.T) []provider.Object {
		t.Helper()
		var all []provider.Object
		token := ""
		for range 100 {
			page, err := p.List(ctx, token)
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			for _, object := range page.Objects {
				if !object.Folder {
					all = append(all, object)
				}
			}
			if token = page.NextPageToken; token == "" {
				return all
			}
		}
		t.Fatal("List never reached the last page")
		return nil
	}

	runResumable(t, p, read)
	runFolders(t, p)

	t.Run("quota reports usage", func(t *testing.T) {
		quota, err := p.Quota(ctx)
		if err != nil {
			t.Fatalf("Quota: %v", err)
		}
		if quota.Used < 0 || quota.Limit < 0 {
			t.Errorf("quota = %+v", quota)
		}
	})

	t.Run("check succeeds", func(t *testing.T) {
		if err := p.Check(ctx); err != nil {
			t.Fatalf("Check: %v", err)
		}
	})

	t.Run("an object can be looked up directly", func(t *testing.T) {
		object, err := p.Put(ctx, provider.Upload{Name: "here.txt", ContentType: "text/plain", Body: strings.NewReader("x")})
		if err != nil {
			t.Fatalf("Put: %v", err)
		}
		if exists, err := p.Exists(ctx, object.ID); err != nil || !exists {
			t.Errorf("after storing: exists = %v, error = %v", exists, err)
		}
		if err := p.Delete(ctx, object.ID); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if exists, err := p.Exists(ctx, object.ID); err != nil || exists {
			t.Errorf("after deleting: exists = %v, error = %v", exists, err)
		}
	})

	t.Run("an object can be described", func(t *testing.T) {
		object := put(t, "details.txt", "hello")
		got, err := p.Describe(ctx, object.ID)
		if err != nil {
			t.Fatalf("Describe: %v", err)
		}
		if got.Name != "details.txt" || got.Size != 5 || got.ContentType != "text/plain" {
			t.Errorf("object = %+v", got)
		}
		if _, err := p.Describe(ctx, "no-such-object"); !errors.Is(err, provider.ErrObjectNotFound) {
			t.Errorf("error = %v, want ErrObjectNotFound", err)
		}
	})

	t.Run("an access token is available", func(t *testing.T) {
		token, err := p.AccessToken(ctx)
		if err != nil || token == "" {
			t.Errorf("token = %q, error = %v", token, err)
		}
	})

	t.Run("a listing says what type an object is", func(t *testing.T) {
		object := put(t, "typed.txt", "hello")
		for _, listed := range listAll(t) {
			if listed.ID == object.ID && listed.ContentType != "text/plain" {
				t.Errorf("ContentType = %q", listed.ContentType)
			}
		}
	})

	t.Run("a stored object reads back", func(t *testing.T) {
		object := put(t, "notes.txt", "hello")
		if object.ID == "" || object.Name != "notes.txt" || object.Size != 5 {
			t.Errorf("object = %+v", object)
		}
		if got := read(t, object.ID); got != "hello" {
			t.Errorf("body = %q", got)
		}
	})

	t.Run("a byte range reads just those bytes", func(t *testing.T) {
		object := put(t, "range.txt", "0123456789")
		tests := []struct {
			name string
			rng  provider.ByteRange
			want string
		}{
			{"the start", provider.ByteRange{Start: 0, End: 3}, "0123"},
			{"the middle", provider.ByteRange{Start: 3, End: 5}, "345"},
			{"the end", provider.ByteRange{Start: 7, End: 9}, "789"},
			{"one byte", provider.ByteRange{Start: 4, End: 4}, "4"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				reader, err := p.Get(ctx, object.ID, &tt.rng)
				if err != nil {
					t.Fatalf("Get: %v", err)
				}
				defer func() { _ = reader.Close() }()
				body, err := io.ReadAll(reader)
				if err != nil {
					t.Fatalf("read body: %v", err)
				}
				if string(body) != tt.want {
					t.Errorf("body = %q, want %q", body, tt.want)
				}
			})
		}
	})

	t.Run("an empty object is allowed", func(t *testing.T) {
		object := put(t, "empty.txt", "")
		if object.Size != 0 {
			t.Errorf("Size = %d", object.Size)
		}
		if got := read(t, object.ID); got != "" {
			t.Errorf("body = %q", got)
		}
	})

	t.Run("the same name never overwrites", func(t *testing.T) {
		first := put(t, "same.txt", "one")
		second := put(t, "same.txt", "two")
		if first.ID == second.ID {
			t.Fatal("both uploads got one ID")
		}
		if got := read(t, first.ID); got != "one" {
			t.Errorf("first body = %q", got)
		}
	})

	t.Run("awkward names survive", func(t *testing.T) {
		for _, name := range []string{"with space.txt", "a/b/../c.txt", "ünï-cødé ✓.txt", "100%.txt", "quote'\".txt"} {
			object := put(t, name, "x")
			found := false
			for _, listed := range listAll(t) {
				found = found || (listed.ID == object.ID && listed.Name == name)
			}
			if !found {
				t.Errorf("name %q did not survive a listing", name)
			}
		}
	})

	t.Run("listing pages through everything", func(t *testing.T) {
		var want []string
		for range ListPageSize*2 + 1 {
			want = append(want, put(t, "page.txt", "x").ID)
		}
		var got []string
		for _, object := range listAll(t) {
			got = append(got, object.ID)
			if slices.Contains(want, object.ID) && object.ModifiedAt.IsZero() {
				t.Errorf("object has no modified time: %+v", object)
			}
		}
		for _, id := range want {
			if !slices.Contains(got, id) {
				t.Errorf("listing is missing %s", id)
			}
		}
	})

	t.Run("deleting removes the object", func(t *testing.T) {
		object := put(t, "gone.txt", "x")
		if err := p.Delete(ctx, object.ID); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, err := p.Get(ctx, object.ID, nil); !errors.Is(err, provider.ErrObjectNotFound) {
			t.Errorf("Get after delete: error = %v, want ErrObjectNotFound", err)
		}
		for _, listed := range listAll(t) {
			if listed.ID == object.ID {
				t.Error("deleted object is still listed")
			}
		}
	})

	t.Run("a missing object has no thumbnail", func(t *testing.T) {
		object := put(t, "gone.txt", "x")
		if err := p.Delete(ctx, object.ID); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, err := p.Thumbnail(ctx, object.ID); !errors.Is(err, provider.ErrObjectNotFound) {
			t.Errorf("error = %v, want ErrObjectNotFound", err)
		}
	})

	t.Run("copies of the same content have the same checksum", func(t *testing.T) {
		put := func(name, body string) provider.Object {
			t.Helper()
			object, err := p.Put(context.Background(), provider.Upload{Name: name, ContentType: "text/plain", Body: strings.NewReader(body)})
			if err != nil {
				t.Fatalf("Put: %v", err)
			}
			described, err := p.Describe(context.Background(), object.ID)
			if err != nil {
				t.Fatalf("Describe: %v", err)
			}
			return described
		}
		one, two, other := put("one.txt", "same"), put("two.txt", "same"), put("other.txt", "different")
		if one.Checksum == "" {
			t.Fatal("no checksum")
		}
		if one.Checksum != two.Checksum {
			t.Errorf("%q and %q differ", one.Checksum, two.Checksum)
		}
		if one.Checksum == other.Checksum {
			t.Errorf("different content, same checksum %q", one.Checksum)
		}
	})

	t.Run("a public link can be made, changed and removed", func(t *testing.T) {
		ctx := context.Background()
		object, err := p.Put(ctx, provider.Upload{Name: SharedPrefix + "one.txt", ContentType: "text/plain", Body: strings.NewReader("x")})
		if err != nil {
			t.Fatalf("Put: %v", err)
		}
		link, err := p.Share(ctx, object.ID, provider.ShareViewer)
		if err != nil {
			t.Fatalf("Share: %v", err)
		}
		if link == "" {
			t.Fatal("no link")
		}
		changed, err := p.Share(ctx, object.ID, provider.ShareEditor)
		if err != nil {
			t.Fatalf("Share again: %v", err)
		}
		if changed != link {
			t.Errorf("link changed from %q to %q", link, changed)
		}
		if err := p.Unshare(ctx, object.ID); err != nil {
			t.Fatalf("Unshare: %v", err)
		}
		if err := p.Unshare(ctx, object.ID); err != nil {
			t.Errorf("Unshare again: %v", err)
		}
	})

	t.Run("a missing object can't be shared, and unsharing it is no error", func(t *testing.T) {
		if _, err := p.Share(context.Background(), "missing", provider.ShareViewer); !errors.Is(err, provider.ErrObjectNotFound) {
			t.Errorf("Share: error = %v, want ErrObjectNotFound", err)
		}
		if err := p.Unshare(context.Background(), "missing"); err != nil {
			t.Errorf("Unshare: %v", err)
		}
	})

	t.Run("missing objects are reported as such", func(t *testing.T) {
		object := put(t, "once.txt", "x")
		if err := p.Delete(ctx, object.ID); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if err := p.Delete(ctx, object.ID); !errors.Is(err, provider.ErrObjectNotFound) {
			t.Errorf("Delete twice: error = %v, want ErrObjectNotFound", err)
		}
	})

	t.Run("a large stream of unknown length arrives intact", func(t *testing.T) {
		// Not a Seeker or a Len-er, so the provider can't learn the size up front.
		body := io.LimitReader(pattern{}, largeBody)
		want := sha256.New()
		object, err := p.Put(ctx, provider.Upload{
			Name: "large.bin", ContentType: "application/octet-stream", Body: io.TeeReader(body, want),
		})
		if err != nil {
			t.Fatalf("Put: %v", err)
		}
		t.Cleanup(func() { _ = p.Delete(ctx, object.ID) })
		if object.Size != largeBody {
			t.Errorf("Size = %d, want %d", object.Size, largeBody)
		}
		reader, err := p.Get(ctx, object.ID, nil)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		defer func() { _ = reader.Close() }()
		got := sha256.New()
		if _, err := io.Copy(got, reader); err != nil {
			t.Fatalf("read body: %v", err)
		}
		if !bytes.Equal(got.Sum(nil), want.Sum(nil)) {
			t.Error("the body changed in transit")
		}
	})

	t.Run("a failing upload stores nothing", func(t *testing.T) {
		before := len(listAll(t))
		boom := errors.New("client went away")
		body := io.MultiReader(strings.NewReader("partial"), failing{boom})
		_, err := p.Put(ctx, provider.Upload{Name: "broken.txt", ContentType: "text/plain", Body: body})
		if err == nil {
			t.Fatal("Put succeeded, want error")
		}
		if after := len(listAll(t)); after != before {
			t.Errorf("objects = %d after a failed upload, want %d", after, before)
		}
	})
}

// pattern is an endless, non-repeating-looking stream.
type pattern struct{}

func (pattern) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(i*31 + i>>8)
	}
	return len(p), nil
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

func runResumable(t *testing.T, p provider.Provider, read func(*testing.T, string) string) {
	t.Helper()
	ctx := context.Background()
	const align = provider.ChunkAlignment
	body := strings.Repeat("a", align) + strings.Repeat("b", align) + "tail"
	total := int64(len(body))

	begin := func(t *testing.T) string {
		t.Helper()
		session, err := p.BeginResumable(ctx, provider.Resumable{Name: "chunks.bin", ContentType: "text/plain", Size: total})
		if err != nil {
			t.Fatalf("BeginResumable: %v", err)
		}
		return session
	}
	send := func(t *testing.T, session string, from, to int64) provider.ResumeState {
		t.Helper()
		state, err := p.PutChunk(ctx, session, provider.Chunk{
			Offset: from,
			Length: to - from,
			Total:  total,
			Body:   strings.NewReader(body[from:to]),
		})
		if err != nil {
			t.Fatalf("PutChunk(%d-%d): %v", from, to, err)
		}
		return state
	}

	t.Run("chunks join up into one object", func(t *testing.T) {
		session := begin(t)
		if state := send(t, session, 0, align); state.Received != align || state.Object != nil {
			t.Fatalf("after one chunk: %+v", state)
		}
		send(t, session, align, 2*align)
		state := send(t, session, 2*align, total)
		if state.Object == nil {
			t.Fatalf("the last chunk finished nothing: %+v", state)
		}
		t.Cleanup(func() { _ = p.Delete(ctx, state.Object.ID) })
		if state.Object.Size != total || state.Object.Name != "chunks.bin" {
			t.Errorf("object = %+v", state.Object)
		}
		if got := read(t, state.Object.ID); got != body {
			t.Errorf("body differs: %d bytes, want %d", len(got), len(body))
		}
	})

	t.Run("status says how far an upload has got", func(t *testing.T) {
		session := begin(t)
		t.Cleanup(func() { _ = p.CancelResumable(ctx, session) })
		state, err := p.ResumableStatus(ctx, session, total)
		if err != nil {
			t.Fatalf("ResumableStatus: %v", err)
		}
		if state.Received != 0 {
			t.Errorf("before any chunk: %+v", state)
		}
		send(t, session, 0, align)
		if state, err = p.ResumableStatus(ctx, session, total); err != nil {
			t.Fatalf("ResumableStatus: %v", err)
		}
		if state.Received != align || state.Object != nil {
			t.Errorf("after one chunk: %+v", state)
		}
	})

	t.Run("status finds a finished upload", func(t *testing.T) {
		session := begin(t)
		send(t, session, 0, align)
		send(t, session, align, 2*align)
		finished := send(t, session, 2*align, total)
		t.Cleanup(func() { _ = p.Delete(ctx, finished.Object.ID) })
		state, err := p.ResumableStatus(ctx, session, total)
		if err != nil {
			t.Fatalf("ResumableStatus: %v", err)
		}
		if state.Object == nil || state.Object.ID != finished.Object.ID {
			t.Errorf("state = %+v, want the finished object", state)
		}
	})

	t.Run("a cancelled upload is gone, and cancelling again is fine", func(t *testing.T) {
		session := begin(t)
		send(t, session, 0, align)
		if err := p.CancelResumable(ctx, session); err != nil {
			t.Fatalf("CancelResumable: %v", err)
		}
		if _, err := p.ResumableStatus(ctx, session, total); !errors.Is(err, provider.ErrSessionExpired) {
			t.Errorf("error = %v, want ErrSessionExpired", err)
		}
		if err := p.CancelResumable(ctx, session); err != nil {
			t.Errorf("cancelling twice: %v", err)
		}
	})
}

func runFolders(t *testing.T, p provider.Provider) {
	t.Helper()
	ctx := context.Background()

	everything := func(t *testing.T) map[string]provider.Object {
		t.Helper()
		found := map[string]provider.Object{}
		token := ""
		for range 100 {
			page, err := p.List(ctx, token)
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			for _, object := range page.Objects {
				found[object.ID] = object
			}
			if token = page.NextPageToken; token == "" {
				return found
			}
		}
		t.Fatal("List never reached the last page")
		return nil
	}
	folder := func(t *testing.T, parent, name string) string {
		t.Helper()
		id, err := p.CreateFolder(ctx, parent, name)
		if err != nil {
			t.Fatalf("CreateFolder: %v", err)
		}
		t.Cleanup(func() { _ = p.Trash(ctx, id) })
		return id
	}

	t.Run("a new folder is listed inside the app's own", func(t *testing.T) {
		id := folder(t, "", "Photos")
		got, ok := everything(t)[id]
		if !ok || !got.Folder || got.Name != "Photos" || got.Parent != p.RootID() {
			t.Errorf("folder = %+v", got)
		}
	})

	t.Run("the app's own folder isn't listed", func(t *testing.T) {
		if _, ok := everything(t)[p.RootID()]; ok {
			t.Error("the listing includes the app's own folder")
		}
	})

	t.Run("folders nest, and files go in them", func(t *testing.T) {
		outer := folder(t, "", "Outer")
		inner := folder(t, outer, "Inner")
		stored, err := p.Put(ctx, provider.Upload{Name: "in.txt", Parent: inner, Body: strings.NewReader("x")})
		if err != nil {
			t.Fatalf("Put: %v", err)
		}
		t.Cleanup(func() { _ = p.Delete(ctx, stored.ID) })
		found := everything(t)
		if found[inner].Parent != outer || found[stored.ID].Parent != inner || found[stored.ID].Folder {
			t.Errorf("inner = %+v, file = %+v", found[inner], found[stored.ID])
		}
	})

	t.Run("a resumable upload goes in its folder", func(t *testing.T) {
		parent := folder(t, "", "Chunks")
		session, err := p.BeginResumable(ctx, provider.Resumable{Name: "c.txt", Size: 1, Parent: parent})
		if err != nil {
			t.Fatalf("BeginResumable: %v", err)
		}
		state, err := p.PutChunk(ctx, session, provider.Chunk{Length: 1, Total: 1, Body: strings.NewReader("x")})
		if err != nil || state.Object == nil {
			t.Fatalf("PutChunk: %+v, %v", state, err)
		}
		t.Cleanup(func() { _ = p.Delete(ctx, state.Object.ID) })
		if got := everything(t)[state.Object.ID]; got.Parent != parent {
			t.Errorf("file = %+v", got)
		}
	})

	t.Run("private tags come back in listings and descriptions", func(t *testing.T) {
		tags := map[string]string{"tributary_part": "a/0/2/0/10"}
		session, err := p.BeginResumable(ctx, provider.Resumable{Name: "tagged.bin", Size: 1, Properties: tags})
		if err != nil {
			t.Fatalf("BeginResumable: %v", err)
		}
		state, err := p.PutChunk(ctx, session, provider.Chunk{Length: 1, Total: 1, Body: strings.NewReader("x")})
		if err != nil || state.Object == nil {
			t.Fatalf("PutChunk: %+v, %v", state, err)
		}
		t.Cleanup(func() { _ = p.Delete(ctx, state.Object.ID) })
		if got := everything(t)[state.Object.ID]; got.Properties["tributary_part"] != "a/0/2/0/10" {
			t.Errorf("listed = %+v", got)
		}
		described, err := p.Describe(ctx, state.Object.ID)
		if err != nil || described.Properties["tributary_part"] != "a/0/2/0/10" {
			t.Errorf("described = %+v, %v", described, err)
		}
	})

	t.Run("a tag can be set and removed on its own", func(t *testing.T) {
		object, err := p.Put(ctx, provider.Upload{Name: "tag-me.txt", ContentType: "text/plain", Body: strings.NewReader("x")})
		if err != nil {
			t.Fatalf("Put: %v", err)
		}
		t.Cleanup(func() { _ = p.Delete(ctx, object.ID) })
		for _, tag := range [][2]string{{"one", "1"}, {"two", "2"}, {"one", ""}} {
			if err := p.Tag(ctx, object.ID, tag[0], tag[1]); err != nil {
				t.Fatalf("Tag(%s=%q): %v", tag[0], tag[1], err)
			}
		}
		described, err := p.Describe(ctx, object.ID)
		if err != nil || len(described.Properties) != 1 || described.Properties["two"] != "2" {
			t.Errorf("described = %+v, %v", described.Properties, err)
		}
		if err := p.Tag(ctx, "missing", "one", "1"); !errors.Is(err, provider.ErrObjectNotFound) {
			t.Errorf("Tag on a missing object: %v", err)
		}
	})

	t.Run("an object can be renamed", func(t *testing.T) {
		id := folder(t, "", "Before")
		if err := p.Rename(ctx, id, "After"); err != nil {
			t.Fatalf("Rename: %v", err)
		}
		if got := everything(t)[id]; got.Name != "After" {
			t.Errorf("name = %q", got.Name)
		}
		if err := p.Rename(ctx, "no-such-object", "x"); !errors.Is(err, provider.ErrObjectNotFound) {
			t.Errorf("error = %v, want ErrObjectNotFound", err)
		}
	})

	t.Run("an object can be moved, and back to the top", func(t *testing.T) {
		target := folder(t, "", "Target")
		id := folder(t, "", "Moving")
		if err := p.Move(ctx, id, target); err != nil {
			t.Fatalf("Move: %v", err)
		}
		if got := everything(t)[id]; got.Parent != target {
			t.Errorf("parent = %q, want %q", got.Parent, target)
		}
		if err := p.Move(ctx, id, ""); err != nil {
			t.Fatalf("Move: %v", err)
		}
		if got := everything(t)[id]; got.Parent != p.RootID() {
			t.Errorf("parent = %q, want the root", got.Parent)
		}
		if err := p.Move(ctx, "no-such-object", target); !errors.Is(err, provider.ErrObjectNotFound) {
			t.Errorf("error = %v, want ErrObjectNotFound", err)
		}
	})

	t.Run("a trashed folder is no longer listed", func(t *testing.T) {
		id := folder(t, "", "Going")
		if err := p.Trash(ctx, id); err != nil {
			t.Fatalf("Trash: %v", err)
		}
		if _, ok := everything(t)[id]; ok {
			t.Error("it's still listed")
		}
		if exists, err := p.Exists(ctx, id); err != nil || exists {
			t.Errorf("exists = %v, error = %v", exists, err)
		}
		if err := p.Trash(ctx, "no-such-object"); !errors.Is(err, provider.ErrObjectNotFound) {
			t.Errorf("error = %v, want ErrObjectNotFound", err)
		}
	})
}
