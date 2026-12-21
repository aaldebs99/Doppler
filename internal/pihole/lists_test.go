package pihole

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

const trickyAdList = "https://lists.example/hosts.txt?raw=1&x=%20y"

func TestAdLists_ListDecodesAllFields(t *testing.T) {
	c, _ := resourceClient(t, 200, `{"lists":[{"address":"https://a.example/l","type":"block","comment":null,"groups":[0,2],"enabled":true,"number":5},{"address":"https://b.example/l","type":"allow","comment":"ok","groups":[],"enabled":false}]}`)
	got, err := c.AdLists(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []AdList{
		{Address: "https://a.example/l", Type: AdListBlock, Comment: "", Groups: []int{0, 2}, Enabled: true},
		{Address: "https://b.example/l", Type: AdListAllow, Comment: "ok", Groups: []int{}, Enabled: false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestAdLists_PathEscapingAndTypeQuery(t *testing.T) {
	c, got := resourceClient(t, 200, `{}`)
	ctx := context.Background()
	// Every reserved byte is escaped, the % of the address's own escape included, so the address
	// is one path segment that Pi-hole decodes back to itself.
	const path = "/api/lists/https%3A%2F%2Flists.example%2Fhosts.txt%3Fraw%3D1%26x%3D%2520y"

	if err := c.AddAdList(ctx, AdListInput{Address: trickyAdList, Type: AdListAllow, Comment: "c", Groups: []int{1}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "POST", "/api/lists", "type=allow", `{"address":"`+trickyAdList+`","comment":"c","groups":[1],"enabled":true}`)

	if err := c.UpdateAdList(ctx, AdListInput{Address: trickyAdList, Type: AdListBlock, Comment: "c", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "PUT", path, "type=block", `{"comment":"c","type":"block","groups":[],"enabled":true}`)

	if err := c.DeleteAdList(ctx, AdListBlock, trickyAdList); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "DELETE", path, "type=block", "")
}

func TestAdLists_RetryPolicies(t *testing.T) {
	run := func(t *testing.T, second func(w http.ResponseWriter), call func(c *Client) error) {
		t.Helper()
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			if n.Add(1) == 1 {
				writeJSON(w, 502, `{}`)
				return
			}
			second(w)
		}))
		defer srv.Close()
		c := newTestClient(t, Options{BaseURL: srv.URL, Retries: 2})
		if err := call(c); err != nil {
			t.Errorf("err = %v, want nil", err)
		}
		if n.Load() != 2 {
			t.Errorf("requests = %d, want 2", n.Load())
		}
	}
	t.Run("add", func(t *testing.T) {
		run(t, func(w http.ResponseWriter) {
			writeJSON(w, 400, `{"error":{"key":"database_error","message":"Could not add to gravity database","hint":"The item is already present"}}`)
		}, func(c *Client) error {
			return c.AddAdList(context.Background(), AdListInput{Address: "https://a.example/l", Type: AdListBlock})
		})
	})
	t.Run("delete", func(t *testing.T) {
		run(t, func(w http.ResponseWriter) {
			writeJSON(w, 404, `{"error":{"key":"not_found","message":"not found"}}`)
		}, func(c *Client) error { return c.DeleteAdList(context.Background(), AdListBlock, "https://a.example/l") })
	})
}

func TestAdLists_ProcessedErrorsIsAPIError(t *testing.T) {
	c, _ := resourceClient(t, 201, `{"processed":{"errors":[{"item":"x","error":"bad"}],"success":[]}}`)
	if err := c.AddAdList(context.Background(), AdListInput{Address: "x", Type: AdListBlock}); asAPIError(err) == nil {
		t.Errorf("err = %v, want *APIError", err)
	}
}

func TestClients_CRUD(t *testing.T) {
	c, got := resourceClient(t, 200, `{"clients":[{"client":"10.0.0.0/24","comment":null,"groups":[0]}]}`)
	ctx := context.Background()
	list, err := c.Clients(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := []ClientEntry{{Client: "10.0.0.0/24", Comment: "", Groups: []int{0}}}; !reflect.DeepEqual(list, want) {
		t.Errorf("got %+v, want %+v", list, want)
	}

	if err := c.AddClient(ctx, ClientInput{Client: "10.0.0.0/24", Comment: "lan"}); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "POST", "/api/clients", "", `{"client":"10.0.0.0/24","comment":"lan","groups":[]}`)

	if err := c.UpdateClient(ctx, ClientInput{Client: "10.0.0.0/24", Comment: "lan", Groups: []int{0, 3}}); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "PUT", "/api/clients/10.0.0.0%2F24", "", `{"comment":"lan","groups":[0,3]}`)

	if err := c.DeleteClient(ctx, "10.0.0.0/24"); err != nil {
		t.Fatal(err)
	}
	expect(t, got, "DELETE", "/api/clients/10.0.0.0%2F24", "", "")
}
