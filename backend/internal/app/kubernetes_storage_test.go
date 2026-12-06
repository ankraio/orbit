package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// routedKubernetesAPI answers GETs for the computer volume with claim (404 when empty), the events list with events
// (empty when empty) and the Deployment as not yet available, and records every other request.
func routedKubernetesAPI(t *testing.T, claim, events string) (*kubernetesCluster, func() []string) {
	t.Helper()
	var mu sync.Mutex
	requests := []string{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		// The volume disappears once deleted, as it does when no pod names it any more.
		if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/persistentvolumeclaims/computer-agent") {
			claim = ""
		}
		current := claim
		mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/persistentvolumeclaims/computer-agent"):
			if current == "" {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte(current))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events"):
			if events == "" {
				events = `{"items":[]}`
			}
			w.Write([]byte(events))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/deployments/computer-agent"):
			w.Write([]byte(`{"metadata":{"generation":1},"status":{"observedGeneration":1,"replicas":1,"updatedReplicas":1,"availableReplicas":0}}`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(server.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if e := os.WriteFile(tokenFile, []byte("service-account-token"), 0o600); e != nil {
		t.Fatal(e)
	}
	return &kubernetesCluster{apiURL: server.URL, tokenFile: tokenFile, client: server.Client()}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), requests...)
	}
}

func storageSpec(size string) computerSpec {
	spec := testComputerSpec()
	spec.storageSize = size
	spec.pullSecretConfig = nil
	return spec
}

func TestEnsureComputerKeepsABoundVolumeAndReplacesAPendingOneOfAnotherSize(t *testing.T) {
	const claimPath = "/api/v1/namespaces/orbit-computers/persistentvolumeclaims/computer-agent"
	for name, scenario := range map[string]struct {
		claim            string
		deleted, patched bool
	}{
		"bound volume keeps its size":      {`{"spec":{"resources":{"requests":{"storage":"10Gi"}}},"status":{"phase":"Bound"}}`, false, false},
		"pending volume of another size":   {`{"spec":{"resources":{"requests":{"storage":"10Gi"}}},"status":{"phase":"Pending"}}`, true, true},
		"pending volume of the right size": {`{"spec":{"resources":{"requests":{"storage":"4Gi"}}},"status":{"phase":"Pending"}}`, false, true},
		"no volume yet":                    {"", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			cluster, requests := routedKubernetesAPI(t, scenario.claim, "")
			if e := cluster.ensureComputer(context.Background(), Agent{ID: "agent", RuntimeToken: "token"}, storageSpec("4Gi")); e != nil {
				t.Fatal(e)
			}
			seen := strings.Join(requests(), "\n")
			if strings.Contains(seen, "DELETE "+claimPath) != scenario.deleted || strings.Contains(seen, "PATCH "+claimPath) != scenario.patched {
				t.Fatalf("requests:\n%s", seen)
			}
			if scenario.deleted {
				deployment := "DELETE /apis/apps/v1/namespaces/orbit-computers/deployments/computer-agent"
				deleteAt, gone, applyAt := strings.Index(seen, "DELETE "+claimPath), strings.LastIndex(seen, "GET "+claimPath), strings.Index(seen, "PATCH "+claimPath)
				if !strings.Contains(seen, deployment) || strings.Index(seen, deployment) > deleteAt || gone < deleteAt || applyAt < gone {
					t.Fatalf("want the never-started computer removed, then its volume, confirmed gone, then applied again:\n%s", seen)
				}
			}
		})
	}
}

func TestWaitForRolloutEndsOnAStorageQuotaRefusal(t *testing.T) {
	now := time.Now().UTC()
	events := `{"items":[
		{"reason":"ProvisioningFailed","message":"failed to provision volume: 422 Unprocessable Entity: quota exceeded: the account may hold at most 300 GiB of storage and already holds 291; free some or ask support to raise the limit","lastTimestamp":"` + now.Format(time.RFC3339) + `","involvedObject":{"kind":"PersistentVolumeClaim","name":"computer-agent"}},
		{"reason":"FailedScheduling","message":"0/1 nodes are available","lastTimestamp":"` + now.Format(time.RFC3339) + `","involvedObject":{"kind":"Pod","name":"computer-other-5d8f-x"}}
	]}`
	cluster, _ := routedKubernetesAPI(t, "", events)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	waitError := cluster.waitForRollout(ctx, "agent", "orbit-computers")
	var reason computerStartError
	if !errors.As(waitError, &reason) || !strings.Contains(reason.message, "quota exceeded: the account may hold at most 300 GiB") || ctx.Err() != nil {
		t.Fatalf("waitForRollout = %v", waitError)
	}
}

func TestComputerWarningIgnoresEarlierStartsAndOtherComputers(t *testing.T) {
	old := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	recent := time.Now().UTC().Format(time.RFC3339)
	events := `{"items":[
		{"reason":"ProvisioningFailed","message":"quota exceeded: full","lastTimestamp":"` + old + `","involvedObject":{"kind":"PersistentVolumeClaim","name":"computer-agent"}},
		{"reason":"ProvisioningFailed","message":"quota exceeded: full","lastTimestamp":"` + recent + `","involvedObject":{"kind":"PersistentVolumeClaim","name":"computer-agentx"}},
		{"reason":"FailedScheduling","message":"0/1 nodes are available: insufficient memory","lastTimestamp":"` + recent + `","involvedObject":{"kind":"Pod","name":"computer-agent-7c9d-abcde"}}
	]}`
	cluster, _ := routedKubernetesAPI(t, "", events)
	warning, final := cluster.computerWarning(context.Background(), "agent", "orbit-computers", time.Now().Add(-time.Minute))
	if final || !strings.Contains(warning, "insufficient memory") {
		t.Fatalf("warning %q final %v", warning, final)
	}
}

func TestRemoveUnusedVolumeReportsAVolumeThatStaysTerminating(t *testing.T) {
	previousTimeout, previousPoll := volumeRemovalTimeout, volumeRemovalPoll
	volumeRemovalTimeout, volumeRemovalPoll = 200*time.Millisecond, 20*time.Millisecond
	defer func() { volumeRemovalTimeout, volumeRemovalPoll = previousTimeout, previousPoll }()
	const pending = `{"spec":{"resources":{"requests":{"storage":"10Gi"}}},"status":{"phase":"Pending"}}`
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/persistentvolumeclaims/computer-agent") {
			w.Write([]byte(pending))
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer server.Close()
	tokenFile := filepath.Join(t.TempDir(), "token")
	os.WriteFile(tokenFile, []byte("token"), 0o600)
	cluster := &kubernetesCluster{apiURL: server.URL, tokenFile: tokenFile, client: server.Client()}
	ensureError := cluster.ensureComputer(context.Background(), Agent{ID: "agent", RuntimeToken: "token"}, storageSpec("4Gi"))
	if ensureError == nil || !strings.Contains(ensureError.Error(), "still being removed") {
		t.Fatalf("ensureComputer = %v", ensureError)
	}
}

func TestComputerClaimSpecUsesTheDefaultStorageClassWhenNoneIsConfigured(t *testing.T) {
	spec := storageSpec("4Gi")
	spec.storageClass = ""
	if _, named := computerClaimSpec(spec)["storageClassName"]; named {
		t.Fatal("an unset storage class must leave storageClassName out so the cluster default provisions the volume")
	}
	spec.storageClass = "fast"
	if computerClaimSpec(spec)["storageClassName"] != "fast" {
		t.Fatal("a configured storage class must be named on the claim")
	}
}
