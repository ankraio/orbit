package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type appliedObject struct {
	path, contentType, fieldManager, authorization string
	object                                         map[string]any
}

// fakeKubernetesAPI records every server-side apply and answers with the given status.
func fakeKubernetesAPI(t *testing.T, status int) (*kubernetesCluster, *[]appliedObject) {
	t.Helper()
	var mu sync.Mutex
	applied := []appliedObject{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var object map[string]any
		_ = json.Unmarshal(body, &object)
		// Reads, such as checking an existing volume, are answered but are not applies.
		if r.Method != http.MethodGet {
			mu.Lock()
			applied = append(applied, appliedObject{r.URL.Path, r.Header.Get("Content-Type"), r.URL.Query().Get("fieldManager"), r.Header.Get("Authorization"), object})
			mu.Unlock()
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"kind":"Status","message":"denied"}`))
	}))
	t.Cleanup(server.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if writeError := os.WriteFile(tokenFile, []byte("service-account-token\n"), 0o600); writeError != nil {
		t.Fatal(writeError)
	}
	return &kubernetesCluster{apiURL: server.URL, tokenFile: tokenFile, client: server.Client()}, &applied
}

func testComputerSpec() computerSpec {
	return computerSpec{
		namespace: "orbit-computers", image: "registry.example/orbit/desktop@sha256:abc", storageClass: "ankra-default", storageSize: "10Gi",
		modelKey: "model-key", modelBaseURL: "https://openrouter.ai/api/v1", model: "google/gemini-2.5-flash-lite", contextLength: "65536",
		pullSecretConfig: []byte(`{"auths":{}}`),
	}
}

func TestEnsureComputerAppliesTheAgentsObjects(t *testing.T) {
	cluster, applied := fakeKubernetesAPI(t, http.StatusOK)
	agent := Agent{ID: "a1b2c3d4e5f60718", RuntimeToken: "runtime-token"}

	if ensureError := cluster.ensureComputer(context.Background(), agent, testComputerSpec()); ensureError != nil {
		t.Fatal(ensureError)
	}

	wantPaths := []string{
		"/api/v1/namespaces/orbit-computers/secrets/orbit-registry",
		"/api/v1/namespaces/orbit-computers/secrets/computer-a1b2c3d4e5f60718",
		"/api/v1/namespaces/orbit-computers/persistentvolumeclaims/computer-a1b2c3d4e5f60718",
		"/api/v1/namespaces/orbit-computers/services/computer-a1b2c3d4e5f60718",
		"/apis/apps/v1/namespaces/orbit-computers/deployments/computer-a1b2c3d4e5f60718",
	}
	if len(*applied) != len(wantPaths) {
		t.Fatalf("applied %d objects, want %d", len(*applied), len(wantPaths))
	}
	for index, item := range *applied {
		if item.path != wantPaths[index] {
			t.Errorf("object %d applied to %q, want %q", index, item.path, wantPaths[index])
		}
		if item.contentType != "application/apply-patch+yaml" || item.fieldManager != "orbit" || item.authorization != "Bearer service-account-token" {
			t.Errorf("object %d was not a server-side apply by orbit: %+v", index, item)
		}
	}

	secretData, _ := (*applied)[1].object["stringData"].(map[string]any)
	if secretData["ORBIT_RUNTIME_TOKEN"] != "runtime-token" || secretData["OPENAI_API_KEY"] != "model-key" {
		t.Errorf("computer Secret = %v, want the runtime token and model key", secretData)
	}
	claim, _ := json.Marshal((*applied)[2].object)
	if !strings.Contains(string(claim), `"storageClassName":"ankra-default"`) || !strings.Contains(string(claim), `"storage":"10Gi"`) {
		t.Errorf("volume claim = %s, want the configured class and size", claim)
	}
	deployment, _ := json.Marshal((*applied)[4].object)
	for _, want := range []string{`"automountServiceAccountToken":false`, `"runAsNonRoot":true`, `"allowPrivilegeEscalation":false`, `"image":"registry.example/orbit/desktop@sha256:abc"`, `"claimName":"computer-a1b2c3d4e5f60718"`, `"name":"orbit-registry"`, `"name":"LLM_CONTEXT_LENGTH","value":"65536"`} {
		if !strings.Contains(string(deployment), want) {
			t.Errorf("deployment lacks %s", want)
		}
	}
}

func TestEnsureComputerSkipsThePullSecretWithoutACredential(t *testing.T) {
	cluster, applied := fakeKubernetesAPI(t, http.StatusOK)
	spec := testComputerSpec()
	spec.pullSecretConfig = nil

	if ensureError := cluster.ensureComputer(context.Background(), Agent{ID: "agent", RuntimeToken: "token"}, spec); ensureError != nil {
		t.Fatal(ensureError)
	}
	for _, item := range *applied {
		if strings.HasSuffix(item.path, "/secrets/orbit-registry") {
			t.Fatal("applied a pull secret without a credential")
		}
	}
}

func TestEnsureComputerReportsARefusedApply(t *testing.T) {
	cluster, _ := fakeKubernetesAPI(t, http.StatusForbidden)

	ensureError := cluster.ensureComputer(context.Background(), Agent{ID: "agent", RuntimeToken: "token"}, testComputerSpec())
	if ensureError == nil || !strings.Contains(ensureError.Error(), "403") {
		t.Fatalf("ensureComputer = %v, want the API server's refusal", ensureError)
	}
}

func TestComputerURLIsTheAgentsServiceInTheRuntimeNamespace(t *testing.T) {
	if got := computerURL("a1b2", "orbit-computers"); got != "http://computer-a1b2.orbit-computers.svc.cluster.local:8081" {
		t.Errorf("computerURL = %q", got)
	}
}

func TestStartInKubernetesModeWithoutAClusterFailsCleanly(t *testing.T) {
	store, storeError := OpenStore(filepath.Join(t.TempDir(), "orbit.db"))
	if storeError != nil {
		t.Fatal(storeError)
	}
	t.Cleanup(func() { store.Close() })
	server := New(store, Config{Password: "long-development-password", Origin: "http://localhost:8080", RuntimeMode: "kubernetes", RuntimeNamespace: "orbit-computers"})
	if seedError := server.Seed(); seedError != nil {
		t.Fatal(seedError)
	}
	if putError := store.Put("agents", "one", Agent{ID: "one", CustomerID: "studio", Name: "Atlas"}); putError != nil {
		t.Fatal(putError)
	}
	handler := server.Handler()
	login := call(handler, "POST", "/api/login", map[string]string{"password": "long-development-password"}, nil)
	session := login.Result().Cookies()[0]

	response := call(handler, "POST", "/api/agents/one/start", map[string]string{}, session)

	if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), `"status":"starting"`) {
		t.Fatalf("start = %d %s, want 202 with the agent starting", response.Code, response.Body)
	}
	var agent Agent
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if getError := store.Get("agents", "one", &agent); getError == nil && agent.Status != "starting" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if agent.Status != "error" || !strings.Contains(agent.Error, "cluster API") {
		t.Fatalf("agent = %+v, want status error naming the cluster API", agent)
	}
	if again := call(handler, "POST", "/api/agents/one/start", map[string]string{}, session); again.Code != http.StatusAccepted {
		t.Fatalf("a second start after the failure = %d, want 202 (the agent must not stay busy)", again.Code)
	}
}

// fakeDeploymentStatus answers GETs for the computer Deployment with each status in turn, repeating the last.
func fakeDeploymentStatus(t *testing.T, statuses ...string) *kubernetesCluster {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/apis/apps/v1/namespaces/orbit-computers/deployments/computer-agent" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		index := calls
		if index >= len(statuses) {
			index = len(statuses) - 1
		}
		calls++
		mu.Unlock()
		_, _ = w.Write([]byte(statuses[index]))
	}))
	t.Cleanup(server.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if writeError := os.WriteFile(tokenFile, []byte("service-account-token"), 0o600); writeError != nil {
		t.Fatal(writeError)
	}
	return &kubernetesCluster{apiURL: server.URL, tokenFile: tokenFile, client: server.Client()}
}

func TestRolledOutRequiresOnlyTheLatestSpecToBeAvailable(t *testing.T) {
	for name, scenario := range map[string]struct {
		status string
		want   bool
	}{
		"generation not observed yet": {`{"metadata":{"generation":3},"status":{"observedGeneration":2,"replicas":1,"updatedReplicas":1,"availableReplicas":1}}`, false},
		"old pod still running":       {`{"metadata":{"generation":3},"status":{"observedGeneration":3,"replicas":2,"updatedReplicas":1,"availableReplicas":1}}`, false},
		"new pod not available yet":   {`{"metadata":{"generation":3},"status":{"observedGeneration":3,"replicas":1,"updatedReplicas":1,"availableReplicas":0}}`, false},
		"rolled out":                  {`{"metadata":{"generation":3},"status":{"observedGeneration":3,"replicas":1,"updatedReplicas":1,"availableReplicas":1}}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			cluster := fakeDeploymentStatus(t, scenario.status)
			got, rolloutError := cluster.rolledOut(context.Background(), "agent", "orbit-computers")
			if rolloutError != nil || got != scenario.want {
				t.Fatalf("rolledOut = %v, %v; want %v", got, rolloutError, scenario.want)
			}
		})
	}
}

func TestWaitForRolloutReturnsOnceTheNewComputerIsAvailable(t *testing.T) {
	cluster := fakeDeploymentStatus(t,
		`{"metadata":{"generation":2},"status":{"observedGeneration":2,"replicas":2,"updatedReplicas":1,"availableReplicas":1}}`,
		`{"metadata":{"generation":2},"status":{"observedGeneration":2,"replicas":1,"updatedReplicas":1,"availableReplicas":1}}`)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if waitError := cluster.waitForRollout(ctx, "agent", "orbit-computers"); waitError != nil {
		t.Fatalf("waitForRollout = %v", waitError)
	}
}
