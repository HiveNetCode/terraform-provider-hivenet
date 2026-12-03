package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New(srv.URL+"/v1/", "secret-token", "test-agent")
	c.sleep = func(context.Context, time.Duration) error { return nil }
	return c
}

func TestListInstancesFollowsCursor(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer secret-token" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.URL.Query().Get("free_text_search"); got != "tf-acc-" {
			t.Errorf("free_text_search = %q", got)
		}
		switch r.URL.Query().Get("cursor") {
		case "":
			_, _ = w.Write([]byte(`{"data":[{"instance_id":"a","name":"tf-acc-1","status":"RUNNING"}],"pagination":{"next":"c2","size":1}}`))
		case "c2":
			_, _ = w.Write([]byte(`{"data":[{"instance_id":"b","name":"tf-acc-2","status":"STOPPED"}],"pagination":{"next":null,"size":1}}`))
		default:
			t.Errorf("unexpected cursor %q", r.URL.Query().Get("cursor"))
		}
	})

	got, err := c.ListInstances(t.Context(), ListInstancesOptions{FreeTextSearch: "tf-acc-"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("got %+v", got)
	}
}

func TestRetriesOn429(t *testing.T) {
	calls := 0
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"instance_id":"a","status":"TERMINATING"}`))
	})

	if err := c.TerminateInstance(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestErrorEnvelope(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"CONFLICT","message":"Conflict.","request_id":"r1"}}`))
	})

	err := c.TerminateInstance(t.Context(), "a")
	if !IsStatus(err, http.StatusConflict) {
		t.Fatalf("err = %v, want 409", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "CONFLICT" || apiErr.RequestID != "r1" {
		t.Fatalf("got %+v", apiErr)
	}
}

func TestGetInstance(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/instances/a":
			_, _ = w.Write([]byte(`{"instance_id":"a","name":"web","status":8,"cpu_count":4,"guest_ready":1}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"Not found.","request_id":"r2"}}`))
		}
	})

	got, err := c.GetInstance(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "web" || got.Status != "STOPPED" || got.CPUCount != 4 || got.GuestReady != "READY" {
		t.Fatalf("got %+v", got)
	}
	if _, err := c.GetInstance(t.Context(), "missing"); !IsStatus(err, http.StatusNotFound) {
		t.Fatalf("err = %v, want 404", err)
	}
}

func TestListRegions(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/regions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"name":"UAE"},{"name":"FR"}]`))
	})

	got, err := c.ListRegions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Name != "FR" {
		t.Fatalf("got %+v", got)
	}
}

func TestListPresetsFiltersAndFollowsCursor(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("region") != "FR" || q.Get("sku") != "" || q.Get("free_text_search") != "RTX 4090" {
			t.Errorf("query = %v", q)
		}
		switch q.Get("cursor") {
		case "":
			_, _ = w.Write([]byte(`{"data":[{"id":"p1","hourly_price":"3.2000"}],"pagination":{"next":"c2","size":1}}`))
		case "c2":
			_, _ = w.Write([]byte(`{"data":[{"id":"p2","price_discounted":""}],"pagination":{"next":null,"size":1}}`))
		default:
			t.Errorf("unexpected cursor %q", q.Get("cursor"))
		}
	})

	got, err := c.ListPresets(t.Context(), ListPresetsOptions{Region: "FR", FreeTextSearch: "RTX 4090"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].HourlyPrice != "3.2000" || got[1].ID != "p2" {
		t.Fatalf("got %+v", got)
	}
}

func TestListImagesVMSendsOnlyType(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.RawQuery; got != "type=vm" {
			t.Errorf("query = %q, want type=vm: the API refuses size and cursor for VM images", got)
		}
		_, _ = w.Write([]byte(`{"data":[{"type":"vm","id":"ubuntu24.04","os_family":"LINUX","gpu_supported":true,"min_disk_gb":20}],
			"pagination":{"next":null,"size":1}}`))
	})

	got, err := c.ListImages(t.Context(), ListImagesOptions{Type: "vm"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "ubuntu24.04" || !got[0].GPUSupported || got[0].MinDiskGB != 20 {
		t.Fatalf("got %+v", got)
	}
}

func TestListImagesContainerMineFollowsCursor(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("type") != "container" || q.Get("mine") != "true" {
			t.Errorf("query = %v", q)
		}
		switch q.Get("cursor") {
		case "":
			_, _ = w.Write([]byte(`{"data":[{"type":"container","id":"c1","created_at":null}],"pagination":{"next":"c2","size":1}}`))
		case "c2":
			_, _ = w.Write([]byte(`{"data":[{"type":"container","id":"c2","created_at":"2026-11-01T10:00:00.000Z"}],"pagination":{"next":null,"size":1}}`))
		default:
			t.Errorf("unexpected cursor %q", q.Get("cursor"))
		}
	})

	got, err := c.ListImages(t.Context(), ListImagesOptions{Type: "container", Mine: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].CreatedAt != nil || got[1].CreatedAt == nil {
		t.Fatalf("got %+v", got)
	}
}

func TestSSHKeys(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/ssh-keys":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, ok := body["name"]; ok {
				t.Errorf("body %v sends an empty name; the API reads it as none only when left out", body)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"k1","name":null,"fingerprint":"SHA256:x","content":"ssh-ed25519 AAAA","created_at":null}`))
		case "GET /v1/ssh-keys/k1":
			_, _ = w.Write([]byte(`{"id":"k1","name":"laptop","fingerprint":null,"content":"ssh-ed25519 AAAA","created_at":"2026-12-01T10:00:00.000Z"}`))
		case "DELETE /v1/ssh-keys/k1":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	})

	created, err := c.CreateSSHKey(t.Context(), CreateSSHKeyRequest{Content: "ssh-ed25519 AAAA"})
	if err != nil || created.ID != "k1" || created.Name != nil || *created.Fingerprint != "SHA256:x" {
		t.Fatalf("create = %+v, %v", created, err)
	}
	got, err := c.GetSSHKey(t.Context(), "k1")
	if err != nil || *got.Name != "laptop" || got.Fingerprint != nil || got.CreatedAt == nil {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if err := c.DeleteSSHKey(t.Context(), "k1"); err != nil {
		t.Fatal(err)
	}
}

func TestCreateInstance(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/instances" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"name": "web", "preset_id": "p1", "image_type": "vm", "image_id": "ubuntu24.04"}
		for k, v := range want {
			if body[k] != v {
				t.Errorf("body[%q] = %q, want %q", k, body[k], v)
			}
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"instance":{"instance_id":"a","name":"web","status":0}}`))
	})

	got, err := c.CreateInstance(t.Context(), CreateInstanceRequest{Name: "web", PresetID: "p1", ImageType: "vm", ImageID: "ubuntu24.04"})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "a" || got.Status != "CREATED" {
		t.Fatalf("got %+v", got)
	}
}

func TestCreateInstanceNotRetriedOnServerError(t *testing.T) {
	calls := 0
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusServiceUnavailable)
	})

	_, err := c.CreateInstance(t.Context(), CreateInstanceRequest{Name: "web"})
	if !IsCreateOutcomeUnknown(err) {
		t.Fatalf("err = %v, want an unknown outcome", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestIsCreateOutcomeUnknown(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{&APIError{StatusCode: http.StatusInternalServerError}, true},
		{&APIError{StatusCode: http.StatusBadGateway}, true},
		{&APIError{StatusCode: http.StatusGatewayTimeout}, true},
		{&APIError{StatusCode: http.StatusConflict}, false},
		{&APIError{StatusCode: http.StatusNotFound}, false},
		{errors.New("connection reset"), true},
		{context.Canceled, true},
	} {
		if got := IsCreateOutcomeUnknown(tc.err); got != tc.want {
			t.Errorf("IsCreateOutcomeUnknown(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
