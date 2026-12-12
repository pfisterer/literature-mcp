// Package zotero reads and writes a person's Zotero library through the Zotero Web API v3 (https://www.zotero.org/support/dev/web_api/v3/basics). The person's API key comes with each MCP request (header Zotero-API-Key) and travels in the request context; it is never stored except as a SHA-256 hash in a short-lived cache of what the key may access, and never logged or put into an error. Library contents are personal data: every request bypasses the upstream cache.
package zotero

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pfisterer/literature-mcp/internal/cache"
	"github.com/pfisterer/literature-mcp/internal/upstream"
)

// ErrNoKey says that the request carried no usable Zotero API key.
var ErrNoKey = errors.New("No Zotero API key: create one at https://www.zotero.org/settings/keys (read access to your library, write access only if items should be added) and enter it in the chat's MCP settings for the Zotero server.")

// KeyHeaders are the request headers a key is read from, in this order.
var KeyHeaders = []string{"Zotero-API-Key", "X-Zotero-API-Key"}

type ctxKey struct{}

// apiKey is the key in the context; its String hides it, so a %v of the context cannot print it.
type apiKey string

func (apiKey) String() string { return "[redacted]" }

// WithKey returns ctx carrying the API key.
func WithKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, ctxKey{}, apiKey(key))
}

// KeyFromHeader returns the first non-empty key header.
func KeyFromHeader(h http.Header) string {
	for _, name := range KeyHeaders {
		if v := strings.TrimSpace(h.Get(name)); v != "" {
			return v
		}
	}
	return ""
}

var keyRE = regexp.MustCompile(`^[A-Za-z0-9]{8,64}$`)

// keyFrom returns the context's key or an error that never contains it: ErrNoKey for none or a placeholder the client did not fill in (LibreChat's {{ZOTERO_API_KEY}}).
func keyFrom(ctx context.Context) (string, error) {
	k, _ := ctx.Value(ctxKey{}).(apiKey)
	s := strings.TrimSpace(string(k))
	if s == "" || strings.Contains(s, "{{") || strings.Contains(s, "}}") || strings.Contains(s, "${") {
		return "", ErrNoKey
	}
	if !keyRE.MatchString(s) {
		return "", errors.New("The Zotero API key has an invalid format (Zotero keys are 24 letters and digits): copy it again from https://www.zotero.org/settings/keys into the chat's MCP settings for the Zotero server.")
	}
	return s, nil
}

// Client talks to the Zotero Web API. C should be an upstream client of its own with the cache disabled; every request sets NoCache anyway.
type Client struct {
	C *upstream.Client
	// Base defaults to https://api.zotero.org.
	Base string
	// KeyTTL is how long what a key may access is remembered (default 10 minutes).
	KeyTTL time.Duration
	// PageSize is the number of items per request of an export (default and most 100).
	PageSize int

	keys *cache.LRU[Access]
}

// New makes a client.
func New(c *upstream.Client, base string, keyTTL time.Duration) *Client {
	if keyTTL <= 0 {
		keyTTL = 10 * time.Minute
	}
	return &Client{C: c, Base: base, KeyTTL: keyTTL, keys: cache.New[Access](1000, keyTTL)}
}

func (z *Client) base() string {
	if z.Base != "" {
		return strings.TrimRight(z.Base, "/")
	}
	return "https://api.zotero.org"
}

// Access is what a key may do (from GET /keys/current).
type Access struct {
	UserID int64
	// Library and Write concern the key owner's personal library.
	Library bool
	Write   bool
	// AllGroups is the access to all groups, Groups the access per group ID.
	AllGroups GroupAccess
	Groups    map[int64]GroupAccess
}

// GroupAccess is the access to a group library.
type GroupAccess struct {
	Library bool
	Write   bool
}

// CanReadGroup says whether the key may read group id.
func (a Access) CanReadGroup(id int64) bool {
	if g, ok := a.Groups[id]; ok {
		return g.Library
	}
	return a.AllGroups.Library
}

func hashKey(k string) string {
	h := sha256.Sum256([]byte(k))
	return hex.EncodeToString(h[:])
}

// response is a successful answer with the headers that matter.
type response struct {
	body  []byte
	total int
}

// do sends one request with the context's key; path starts with "/".
func (z *Client) do(ctx context.Context, method, path string, q url.Values, body []byte, extra http.Header) (response, error) {
	key, err := keyFrom(ctx)
	if err != nil {
		return response{}, err
	}
	u := z.base() + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	h := http.Header{"Zotero-Api-Key": {key}, "Zotero-Api-Version": {"3"}}
	for k, v := range extra {
		h[k] = v
	}
	total := -1
	req := upstream.Request{Upstream: "zotero", Method: method, URL: u, Accept: "application/json", Header: h, NoCache: true, Body: body, OnHeader: func(rh http.Header) {
		if n, err := strconv.Atoi(rh.Get("Total-Results")); err == nil {
			total = n
		}
	}}
	if body != nil {
		req.ContentType = "application/json"
	}
	res, err := z.C.Get(ctx, req)
	if err != nil {
		return response{}, err
	}
	switch {
	case res.Status >= 200 && res.Status < 300:
		return response{body: res.Body, total: total}, nil
	case res.Status == http.StatusForbidden:
		return response{}, errors.New("zotero: access denied (HTTP 403): the API key is invalid or revoked, or it lacks the access needed for this library or action; check it at https://www.zotero.org/settings/keys")
	case res.Status == http.StatusNotFound:
		return response{}, errNotFound
	case res.Status == http.StatusPreconditionFailed:
		return response{}, errors.New("zotero: this write was already processed (HTTP 412); search the library before trying again")
	}
	msg := strings.TrimSpace(string(res.Body))
	if len(msg) > 200 || strings.ContainsAny(msg, "<{") {
		msg = ""
	}
	if msg != "" {
		return response{}, fmt.Errorf("zotero: request rejected (HTTP %d): %s", res.Status, msg)
	}
	return response{}, fmt.Errorf("zotero: request rejected (HTTP %d)", res.Status)
}

var errNotFound = errors.New("zotero: not found (HTTP 404)")

// Key returns what the context's key may access, remembered for KeyTTL under the key's hash.
func (z *Client) Key(ctx context.Context) (Access, error) {
	key, err := keyFrom(ctx)
	if err != nil {
		return Access{}, err
	}
	h := hashKey(key)
	if a, ok := z.keys.Get(h); ok {
		return a, nil
	}
	res, err := z.do(ctx, http.MethodGet, "/keys/current", nil, nil, nil)
	if errors.Is(err, errNotFound) {
		err = errors.New("zotero: the API key is unknown to Zotero (invalid or revoked); create a new one at https://www.zotero.org/settings/keys")
	}
	if err != nil {
		return Access{}, err
	}
	// The answer also contains the key itself and the user name; only the IDs and permissions are decoded.
	var v struct {
		UserID int64 `json:"userID"`
		Access struct {
			User struct {
				Library bool `json:"library"`
				Write   bool `json:"write"`
			} `json:"user"`
			Groups map[string]struct {
				Library bool `json:"library"`
				Write   bool `json:"write"`
			} `json:"groups"`
		} `json:"access"`
	}
	if err := json.Unmarshal(res.body, &v); err != nil || v.UserID == 0 {
		return Access{}, errors.New("zotero: unexpected answer to the key check")
	}
	a := Access{UserID: v.UserID, Library: v.Access.User.Library, Write: v.Access.User.Write, Groups: map[int64]GroupAccess{}}
	for id, g := range v.Access.Groups {
		ga := GroupAccess{Library: g.Library, Write: g.Write}
		if id == "all" {
			a.AllGroups = ga
		} else if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			a.Groups[n] = ga
		}
	}
	z.keys.Put(h, a)
	return a, nil
}

// Library is a resolved library: Prefix is /users/<id> or /groups/<id>.
type Library struct {
	Prefix string
	// Name is "user library" or the group's name.
	Name    string
	GroupID int64
}

// Library resolves what the user named: empty, "user", "me" or "my" for the personal library, else a group ID or a group's name (case-insensitive) that the key may read.
func (z *Client) Library(ctx context.Context, a Access, which string) (Library, error) {
	which = strings.TrimSpace(which)
	switch strings.ToLower(which) {
	case "", "user", "me", "my", "personal", "my library", "user library":
		if !a.Library {
			return Library{}, errors.New("zotero: the API key has no read access to your personal library; allow \"Allow library access\" for the key at https://www.zotero.org/settings/keys")
		}
		return Library{Prefix: "/users/" + strconv.FormatInt(a.UserID, 10), Name: "user library"}, nil
	}
	groups, err := z.Groups(ctx, a)
	if err != nil {
		return Library{}, err
	}
	id, idErr := strconv.ParseInt(which, 10, 64)
	for _, g := range groups {
		if (idErr == nil && g.ID == id) || strings.EqualFold(g.Name, which) {
			if !a.CanReadGroup(g.ID) {
				return Library{}, fmt.Errorf("zotero: the API key may not read the group library %q; allow group access for the key at https://www.zotero.org/settings/keys", g.Name)
			}
			return Library{Prefix: "/groups/" + strconv.FormatInt(g.ID, 10), Name: g.Name, GroupID: g.ID}, nil
		}
	}
	return Library{}, fmt.Errorf("zotero: no group %q among the groups this API key can see; use zotero_collections to list them", which)
}

// Group is a group library the key can see.
type Group struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	NumItems int    `json:"items,omitempty" jsonschema:"number of items in the group library"`
	Readable bool   `json:"readable" jsonschema:"whether this API key may read the group's library"`
}

// Groups lists the groups the key's owner belongs to (GET /users/<id>/groups).
func (z *Client) Groups(ctx context.Context, a Access) ([]Group, error) {
	q := url.Values{"limit": {"100"}}
	res, err := z.do(ctx, http.MethodGet, "/users/"+strconv.FormatInt(a.UserID, 10)+"/groups", q, nil, nil)
	if err != nil {
		return nil, err
	}
	var v []struct {
		ID   int64 `json:"id"`
		Meta struct {
			NumItems int `json:"numItems"`
		} `json:"meta"`
		Data struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.body, &v); err != nil {
		return nil, errors.New("zotero: unexpected answer listing groups")
	}
	out := make([]Group, 0, len(v))
	for _, g := range v {
		out = append(out, Group{ID: g.ID, Name: g.Data.Name, NumItems: g.Meta.NumItems, Readable: a.CanReadGroup(g.ID)})
	}
	return out, nil
}

// Collection is one collection of a library.
type Collection struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	ParentKey string `json:"-"`
	Parent    string `json:"parent,omitempty" jsonschema:"name of the parent collection"`
	NumItems  int    `json:"items" jsonschema:"number of items directly in the collection"`
}

// maxCollections bounds how many collections are read (10 requests).
const maxCollections = 1000

// Collections lists all collections of the library with their parents' names.
func (z *Client) Collections(ctx context.Context, lib Library) ([]Collection, error) {
	var out []Collection
	for start := 0; start < maxCollections; start += 100 {
		q := url.Values{"limit": {"100"}, "start": {strconv.Itoa(start)}, "sort": {"title"}}
		res, err := z.do(ctx, http.MethodGet, lib.Prefix+"/collections", q, nil, nil)
		if err != nil {
			return nil, err
		}
		var v []struct {
			Key  string `json:"key"`
			Meta struct {
				NumItems int `json:"numItems"`
			} `json:"meta"`
			Data struct {
				Name string `json:"name"`
				// ParentCollection is false at the top level, else the parent's key.
				ParentCollection json.RawMessage `json:"parentCollection"`
			} `json:"data"`
		}
		if err := json.Unmarshal(res.body, &v); err != nil {
			return nil, errors.New("zotero: unexpected answer listing collections")
		}
		for _, c := range v {
			var parent string
			_ = json.Unmarshal(c.Data.ParentCollection, &parent)
			out = append(out, Collection{Key: c.Key, Name: c.Data.Name, ParentKey: parent, NumItems: c.Meta.NumItems})
		}
		if len(v) < 100 || (res.total >= 0 && start+100 >= res.total) {
			break
		}
	}
	names := map[string]string{}
	for _, c := range out {
		names[c.Key] = c.Name
	}
	for i := range out {
		out[i].Parent = names[out[i].ParentKey]
	}
	return out, nil
}

var itemKeyRE = regexp.MustCompile(`^[A-Z0-9]{8}$`)

// IsItemKey says whether s looks like a Zotero object key (8 letters and digits).
func IsItemKey(s string) bool { return itemKeyRE.MatchString(strings.ToUpper(strings.TrimSpace(s))) }

// FindCollection finds a collection by key or by name (case-insensitive; an exact key wins); several with that name are an error listing their parents.
func FindCollection(cols []Collection, which string) (Collection, error) {
	which = strings.TrimSpace(which)
	for _, c := range cols {
		if c.Key == strings.ToUpper(which) {
			return c, nil
		}
	}
	var found []Collection
	for _, c := range cols {
		if strings.EqualFold(strings.TrimSpace(c.Name), which) {
			found = append(found, c)
		}
	}
	switch len(found) {
	case 0:
		return Collection{}, fmt.Errorf("no collection %q in this library; use zotero_collections to list them", which)
	case 1:
		return found[0], nil
	}
	var where []string
	for _, c := range found {
		p := c.Parent
		if p == "" {
			p = "top level"
		}
		where = append(where, c.Key+" (in "+p+")")
	}
	return Collection{}, fmt.Errorf("several collections are named %q: %s; pass the key instead", which, strings.Join(where, ", "))
}

// Subcollections returns root and all collections below it.
func Subcollections(cols []Collection, root string) []string {
	out := []string{root}
	for i := 0; i < len(out); i++ {
		for _, c := range cols {
			if c.ParentKey == out[i] {
				out = append(out, c.Key)
			}
		}
	}
	return out
}

// Query selects items.
type Query struct {
	Q          string
	Everything bool
	Collection string
	Tag        string
	ItemType   string
	// ItemKeys selects these items (at most 50); Collection and Q are ignored then.
	ItemKeys []string
	Limit    int
	Start    int
	// Export adds an export format (bibtex, biblatex) to each item.
	Export string
}

// Items returns top-level items (no attachments or notes) and Zotero's total for the query (less the notes and attachments of this page).
func (z *Client) Items(ctx context.Context, lib Library, q Query) ([]Item, int, error) {
	items, raw, total, err := z.items(ctx, lib, q)
	return items, max(total-(raw-len(items)), len(items)), err
}

// items also returns how many objects Zotero sent (notes included) and its total.
func (z *Client) items(ctx context.Context, lib Library, q Query) ([]Item, int, int, error) {
	v := url.Values{}
	path := lib.Prefix + "/items/top"
	if len(q.ItemKeys) > 0 {
		path = lib.Prefix + "/items"
		v.Set("itemKey", strings.Join(q.ItemKeys, ","))
	} else if q.Collection != "" {
		path = lib.Prefix + "/collections/" + url.PathEscape(q.Collection) + "/items/top"
	}
	if q.Q != "" && len(q.ItemKeys) == 0 {
		v.Set("q", q.Q)
		v.Set("qmode", "titleCreatorYear")
		if q.Everything {
			v.Set("qmode", "everything")
		}
	}
	if q.Tag != "" {
		v.Set("tag", q.Tag)
	}
	if q.ItemType != "" {
		v.Set("itemType", q.ItemType)
	} else {
		v.Set("itemType", "-attachment")
	}
	v.Set("limit", strconv.Itoa(min(max(q.Limit, 1), 100)))
	if q.Start > 0 {
		v.Set("start", strconv.Itoa(q.Start))
	}
	if q.Export != "" {
		v.Set("include", "data,"+q.Export)
	}
	res, err := z.do(ctx, http.MethodGet, path, v, nil, nil)
	if errors.Is(err, errNotFound) && q.Collection != "" {
		err = errors.New("zotero: no such collection in this library")
	}
	if err != nil {
		return nil, 0, 0, err
	}
	var raw []apiItem
	if err := json.Unmarshal(res.body, &raw); err != nil {
		return nil, 0, 0, errors.New("zotero: unexpected answer listing items")
	}
	out := make([]Item, 0, len(raw))
	for _, r := range raw {
		switch r.Data.ItemType {
		case "attachment", "note", "annotation":
			continue
		}
		out = append(out, r.item())
	}
	total := res.total
	if total < 0 {
		total = len(raw)
	}
	return out, len(raw), total, nil
}

// CreateItem adds one item (Zotero item JSON) to the library; a fresh Zotero-Write-Token makes retries of the same request idempotent.
func (z *Client) CreateItem(ctx context.Context, lib Library, item map[string]any) (string, error) {
	body, err := json.Marshal([]map[string]any{item})
	if err != nil {
		return "", err
	}
	tok := make([]byte, 16)
	_, _ = rand.Read(tok)
	res, err := z.do(ctx, http.MethodPost, lib.Prefix+"/items", nil, body, http.Header{"Zotero-Write-Token": {hex.EncodeToString(tok)}})
	if err != nil {
		return "", err
	}
	var v struct {
		Successful map[string]struct {
			Key string `json:"key"`
		} `json:"successful"`
		Success map[string]string `json:"success"`
		Failed  map[string]struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"failed"`
	}
	if err := json.Unmarshal(res.body, &v); err != nil {
		return "", errors.New("zotero: unexpected answer to the write")
	}
	if s, ok := v.Successful["0"]; ok && s.Key != "" {
		return s.Key, nil
	}
	if k := v.Success["0"]; k != "" {
		return k, nil
	}
	if f, ok := v.Failed["0"]; ok {
		return "", fmt.Errorf("zotero: the item was not created (code %d): %s", f.Code, f.Message)
	}
	return "", errors.New("zotero: the item was not created")
}

// AddToCollection puts an existing item into one more collection (its other collections stay); version is the item's version as read, so a change made in between is not overwritten (Zotero answers 412 then).
func (z *Client) AddToCollection(ctx context.Context, lib Library, it Item, collection string) error {
	cols := append(slices.Clone(it.CollectionKeys), collection)
	body, err := json.Marshal(map[string]any{"collections": cols})
	if err != nil {
		return err
	}
	_, err = z.do(ctx, http.MethodPatch, lib.Prefix+"/items/"+url.PathEscape(it.Key), nil, body, http.Header{"If-Unmodified-Since-Version": {strconv.Itoa(it.Version)}})
	return err
}
