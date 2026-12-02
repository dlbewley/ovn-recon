package mcpauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// reviewer is a fake clientset that authenticates every token as "alice",
// valid for the given audiences, and allows her everything.
func reviewer(audiences []string) (*fake.Clientset, *[]authenticationv1.TokenReviewSpec) {
	clientset := fake.NewSimpleClientset()
	var specs []authenticationv1.TokenReviewSpec
	clientset.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview).DeepCopy()
		specs = append(specs, review.Spec)
		review.Status = authenticationv1.TokenReviewStatus{
			Authenticated: true,
			User:          authenticationv1.UserInfo{Username: "alice"},
			Audiences:     audiences,
		}
		return true, review, nil
	})
	clientset.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
		review.Status.Allowed = true
		return true, review, nil
	})
	return clientset, &specs
}

func call(authenticator *Authenticator, token string) int {
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()
	authenticator.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)
	return rr.Code
}

func TestAudiencesAreAskedForAndChecked(t *testing.T) {
	// The API server says the token is good for the audience asked for.
	clientset, specs := reviewer([]string{"ovn-recon-mcp"})
	authenticator, err := New(Config{Client: clientset, Audiences: []string{"ovn-recon-mcp"}})
	if err != nil {
		t.Fatal(err)
	}
	if code := call(authenticator, "t1"); code != http.StatusOK {
		t.Errorf("token for the required audience: %d, want 200", code)
	}
	if len(*specs) != 1 || len((*specs)[0].Audiences) != 1 || (*specs)[0].Audiences[0] != "ovn-recon-mcp" {
		t.Errorf("TokenReview specs = %+v, want the required audience", *specs)
	}

	// An API server that answers "authenticated" without confirming the
	// audience has not checked it, and the token is refused.
	for _, answered := range [][]string{nil, {"https://kubernetes.default.svc"}} {
		clientset, _ := reviewer(answered)
		authenticator, err := New(Config{Client: clientset, Audiences: []string{"ovn-recon-mcp"}})
		if err != nil {
			t.Fatal(err)
		}
		if code := call(authenticator, "t1"); code != http.StatusUnauthorized {
			t.Errorf("review answered audiences %v: %d, want 401", answered, code)
		}
	}

	// With none required, none is asked for: the API server's own applies.
	clientset, specs = reviewer(nil)
	authenticator, err = New(Config{Client: clientset})
	if err != nil {
		t.Fatal(err)
	}
	if code := call(authenticator, "t1"); code != http.StatusOK || len((*specs)[0].Audiences) != 0 {
		t.Errorf("no audience required: %d with spec %+v", code, (*specs)[0])
	}
}

func TestVerdictsAreReusedOnlyForTheTTL(t *testing.T) {
	clientset, specs := reviewer(nil)
	authenticator, err := New(Config{Client: clientset, CacheTTL: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	authenticator.now = func() time.Time { return now }

	call(authenticator, "t1")
	call(authenticator, "t1")
	if len(*specs) != 1 {
		t.Errorf("reviews within the TTL = %d, want 1", len(*specs))
	}
	call(authenticator, "t2")
	if len(*specs) != 2 {
		t.Errorf("a different token was answered from another's verdict")
	}
	now = now.Add(31 * time.Second)
	call(authenticator, "t1")
	if len(*specs) != 3 {
		t.Errorf("reviews after the TTL = %d, want 3", len(*specs))
	}

	// What is kept is a digest: the token itself is nowhere in the cache.
	for key := range authenticator.cache {
		if string(key[:]) == "t1" || string(key[:]) == "t2" {
			t.Error("the cache is keyed by the token itself")
		}
	}

	// The cache is bounded.
	for i := 0; i < cacheLimit+10; i++ {
		call(authenticator, "bulk-"+time.Duration(i).String())
	}
	if len(authenticator.cache) > cacheLimit {
		t.Errorf("cache holds %d verdicts, limit %d", len(authenticator.cache), cacheLimit)
	}
}

func TestNewRefusesWhatItCannotServe(t *testing.T) {
	clientset, _ := reviewer(nil)
	for name, config := range map[string]Config{
		"no client":                       {},
		"resource URL without a scheme":   {Client: clientset, ResourceURL: "mcp.example.test/mcp"},
		"plain http authorization server": {Client: clientset, AuthorizationServers: []string{"http://idp.example.test"}},
	} {
		if _, err := New(config); err == nil {
			t.Errorf("%s: New succeeded", name)
		}
	}
}
