package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// In the kubernetes runtime mode Orbit runs each agent's computer in one namespace of the cluster it runs on: a
// Secret with the runtime token and model key, a persistent home volume, a Deployment and a Service per agent,
// applied with server-side apply so starting a computer again converges instead of failing. The namespace, Orbit's
// namespace-scoped Role and the NetworkPolicy that admits only Orbit are declared in the Ankra stack.

const (
	kubernetesServiceAccountDirectory = "/var/run/secrets/kubernetes.io/serviceaccount"
	kubernetesFieldManager            = "orbit"
	computerPort                      = 8081
)

type kubernetesCluster struct {
	apiURL    string
	tokenFile string
	client    *http.Client
}

// inClusterKubernetes reads the API server address and CA that Kubernetes gives every pod. The token is re-read on
// each request because projected service account tokens rotate.
func inClusterKubernetes() (*kubernetesCluster, error) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, fmt.Errorf("the kubernetes runtime mode needs to run inside a Kubernetes pod")
	}
	certificateAuthority, readError := os.ReadFile(kubernetesServiceAccountDirectory + "/ca.crt")
	if readError != nil {
		return nil, fmt.Errorf("reading the service account CA: %w", readError)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certificateAuthority) {
		return nil, fmt.Errorf("the service account CA holds no certificate")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	return &kubernetesCluster{
		apiURL:    "https://" + net.JoinHostPort(host, port),
		tokenFile: kubernetesServiceAccountDirectory + "/token",
		client:    &http.Client{Transport: transport, Timeout: 30 * time.Second},
	}, nil
}

func (cluster *kubernetesCluster) apply(ctx context.Context, path string, object map[string]any) error {
	body, encodeError := json.Marshal(object)
	if encodeError != nil {
		return encodeError
	}
	serviceAccountToken, tokenError := os.ReadFile(cluster.tokenFile)
	if tokenError != nil {
		return fmt.Errorf("reading the service account token: %w", tokenError)
	}
	request, requestError := http.NewRequestWithContext(ctx, http.MethodPatch, cluster.apiURL+path+"?fieldManager="+kubernetesFieldManager+"&force=true", bytes.NewReader(body))
	if requestError != nil {
		return requestError
	}
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(serviceAccountToken)))
	request.Header.Set("Content-Type", "application/apply-patch+yaml")
	request.Header.Set("Accept", "application/json")
	response, sendError := cluster.client.Do(request)
	if sendError != nil {
		return sendError
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 2048))
		return fmt.Errorf("applying %s: %s: %s", path, response.Status, strings.TrimSpace(string(detail)))
	}
	return nil
}

// request sends one call to the Kubernetes API with the service account token and returns the response.
func (cluster *kubernetesCluster) request(ctx context.Context, method, path string) (*http.Response, error) {
	serviceAccountToken, tokenError := os.ReadFile(cluster.tokenFile)
	if tokenError != nil {
		return nil, fmt.Errorf("reading the service account token: %w", tokenError)
	}
	request, requestError := http.NewRequestWithContext(ctx, method, cluster.apiURL+path, nil)
	if requestError != nil {
		return nil, requestError
	}
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(serviceAccountToken)))
	request.Header.Set("Accept", "application/json")
	return cluster.client.Do(request)
}

// claimState is a computer volume's phase and requested size; found is false when it does not exist.
func (cluster *kubernetesCluster) claimState(ctx context.Context, path string) (found bool, phase, size string, err error) {
	response, sendError := cluster.request(ctx, http.MethodGet, path)
	if sendError != nil {
		return false, "", "", sendError
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return false, "", "", nil
	}
	if response.StatusCode != http.StatusOK {
		return false, "", "", fmt.Errorf("reading %s: %s", path, response.Status)
	}
	var claim struct {
		Spec struct {
			Resources struct {
				Requests struct {
					Storage string `json:"storage"`
				} `json:"requests"`
			} `json:"resources"`
		} `json:"spec"`
		Status struct {
			Phase string `json:"phase"`
		} `json:"status"`
	}
	if decodeError := json.NewDecoder(response.Body).Decode(&claim); decodeError != nil {
		return false, "", "", decodeError
	}
	return true, claim.Status.Phase, claim.Spec.Resources.Requests.Storage, nil
}

// computerSpec is everything a computer needs that is not the agent itself.
type computerSpec struct {
	namespace, image, storageClass, storageSize  string
	modelKey, modelBaseURL, model, contextLength string
	ankraURL                                     string
	pullSecretConfig                             []byte
}

func computerName(agentID string) string { return "computer-" + agentID }

func computerURL(agentID, namespace string) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", computerName(agentID), namespace, computerPort)
}

// ensureComputer applies the agent's computer objects. It is safe to call for a computer that already exists.
func (cluster *kubernetesCluster) ensureComputer(ctx context.Context, agent Agent, spec computerSpec) error {
	name := computerName(agent.ID)
	labels := map[string]any{"app": "orbit-computer", "orbit.ankra.io/agent": agent.ID}
	namespacePath := "/api/v1/namespaces/" + spec.namespace
	metadata := func(objectName string) map[string]any {
		return map[string]any{"name": objectName, "namespace": spec.namespace, "labels": labels}
	}
	if len(spec.pullSecretConfig) > 0 {
		pullSecret := map[string]any{
			"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/dockerconfigjson",
			"metadata": map[string]any{"name": "orbit-registry", "namespace": spec.namespace},
			"data":     map[string]any{".dockerconfigjson": base64.StdEncoding.EncodeToString(spec.pullSecretConfig)},
		}
		if applyError := cluster.apply(ctx, namespacePath+"/secrets/orbit-registry", pullSecret); applyError != nil {
			return applyError
		}
	}
	objects := []struct {
		path   string
		object map[string]any
	}{
		{namespacePath + "/secrets/" + name, map[string]any{
			"apiVersion": "v1", "kind": "Secret", "type": "Opaque", "metadata": metadata(name),
			"stringData": map[string]any{"ORBIT_RUNTIME_TOKEN": agent.RuntimeToken, "OPENAI_API_KEY": spec.modelKey},
		}},
		{namespacePath + "/persistentvolumeclaims/" + name, map[string]any{
			"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": metadata(name),
			"spec": computerClaimSpec(spec),
		}},
		{namespacePath + "/services/" + name, map[string]any{
			"apiVersion": "v1", "kind": "Service", "metadata": metadata(name),
			"spec": map[string]any{
				"selector": labels,
				"ports":    []any{map[string]any{"name": "http", "port": computerPort, "targetPort": "http"}},
			},
		}},
		{"/apis/apps/v1/namespaces/" + spec.namespace + "/deployments/" + name, computerDeployment(name, labels, metadata(name), spec)},
	}
	// A volume's size can only grow, and a bound volume holds the agent's home: keep a bound one as it is. An unbound
	// one holds nothing yet, so one requested at another size (or refused by the provisioner) is replaced.
	claimPath := namespacePath + "/persistentvolumeclaims/" + name
	found, phase, size, claimError := cluster.claimState(ctx, claimPath)
	if claimError != nil {
		return claimError
	}
	skipClaim := found && phase == "Bound"
	if found && phase == "Pending" && size != spec.storageSize {
		if replaceError := cluster.removeUnusedVolume(ctx, spec.namespace, name, claimPath); replaceError != nil {
			return replaceError
		}
	}
	for _, item := range objects {
		if skipClaim && item.path == claimPath {
			continue
		}
		if applyError := cluster.apply(ctx, item.path, item.object); applyError != nil {
			return applyError
		}
	}
	return nil
}

// removeUnusedVolume deletes a computer that never started and its unbound volume, and waits until the volume is
// gone. Kubernetes keeps a volume that any pod still names, even one that never ran, so the Deployment goes first;
// a volume requested again before the old one is gone would be lost along with it.
func (cluster *kubernetesCluster) removeUnusedVolume(ctx context.Context, namespace, name, claimPath string) error {
	for _, path := range []string{"/apis/apps/v1/namespaces/" + namespace + "/deployments/" + name, claimPath} {
		response, deleteError := cluster.request(ctx, http.MethodDelete, path)
		if deleteError != nil {
			return deleteError
		}
		response.Body.Close()
		if response.StatusCode >= 300 && response.StatusCode != http.StatusNotFound {
			return fmt.Errorf("removing %s: %s", path, response.Status)
		}
	}
	waitContext, cancel := context.WithTimeout(ctx, volumeRemovalTimeout)
	defer cancel()
	for {
		found, _, _, claimError := cluster.claimState(waitContext, claimPath)
		if claimError == nil && !found {
			return nil
		}
		select {
		case <-waitContext.Done():
			return fmt.Errorf("the computer's earlier volume %s is still being removed; open the agent again in a moment", name)
		case <-time.After(volumeRemovalPoll):
		}
	}
}

// volumeRemovalTimeout bounds the wait for a replaced volume to disappear; volumeRemovalPoll is how often it is checked.
var volumeRemovalTimeout, volumeRemovalPoll = 90 * time.Second, 2 * time.Second

// computerStartError is a reason the cluster gave for not starting a computer, worded for the person waiting on it.
type computerStartError struct{ message string }

func (e computerStartError) Error() string { return e.message }

// computerWarning returns the latest warning Kubernetes recorded since a time for the computer's volume or pods, and
// whether it is final: a refused volume will not be created by waiting longer. Events outlive the objects they name
// by an hour, so a warning from an earlier start is ignored.
func (cluster *kubernetesCluster) computerWarning(ctx context.Context, agentID, namespace string, since time.Time) (string, bool) {
	response, sendError := cluster.request(ctx, http.MethodGet, "/api/v1/namespaces/"+namespace+"/events?fieldSelector=type%3DWarning")
	if sendError != nil {
		return "", false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", false
	}
	var events struct {
		Items []struct {
			Reason         string `json:"reason"`
			Message        string `json:"message"`
			LastTimestamp  string `json:"lastTimestamp"`
			EventTime      string `json:"eventTime"`
			InvolvedObject struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"involvedObject"`
		} `json:"items"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&events) != nil {
		return "", false
	}
	name := computerName(agentID)
	latest, latestAt, final := "", "", false
	for _, event := range events.Items {
		object := event.InvolvedObject
		if object.Name != name && !strings.HasPrefix(object.Name, name+"-") {
			continue
		}
		at := event.LastTimestamp
		if at == "" {
			at = event.EventTime
		}
		recorded, parseError := time.Parse(time.RFC3339Nano, at)
		if parseError != nil || recorded.Before(since) || at < latestAt {
			continue
		}
		latestAt = at
		switch {
		case event.Reason == "ProvisioningFailed" && strings.Contains(event.Message, "quota exceeded"):
			latest, final = "The computer's storage could not be created: "+storageQuotaDetail(event.Message), true
		case event.Reason == "ProvisioningFailed":
			latest, final = "The computer's storage could not be created: "+event.Message, false
		case event.Reason == "FailedScheduling":
			latest, final = "The cluster has no room for the computer yet: "+event.Message, false
		case event.Reason == "Failed" || event.Reason == "BackOff":
			latest, final = "The computer failed to start: "+event.Message, false
		}
	}
	return latest, final
}

// storageQuotaDetail keeps the provider's own explanation of a full storage quota.
func storageQuotaDetail(message string) string {
	if index := strings.Index(message, "quota exceeded"); index >= 0 {
		return message[index:] + "."
	}
	return message
}

// computerDeployment matches deploy/manifests/computer.json: one replica recreated in place, no service account
// token, every capability dropped, the home directory on the agent's own volume.
func computerDeployment(name string, labels, metadata map[string]any, spec computerSpec) map[string]any {
	tcpProbe := func(periodSeconds, failureThreshold int) map[string]any {
		return map[string]any{"tcpSocket": map[string]any{"port": computerPort}, "periodSeconds": periodSeconds, "failureThreshold": failureThreshold}
	}
	return map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment", "metadata": metadata,
		"spec": map[string]any{
			"replicas": 1, "strategy": map[string]any{"type": "Recreate"},
			"selector": map[string]any{"matchLabels": labels},
			"template": map[string]any{
				"metadata": map[string]any{"labels": labels},
				"spec": map[string]any{
					"automountServiceAccountToken": false,
					"imagePullSecrets":             []any{map[string]any{"name": "orbit-registry"}},
					"securityContext": map[string]any{
						"runAsUser": 1000, "runAsGroup": 1000, "fsGroup": 1000, "runAsNonRoot": true,
						"seccompProfile": map[string]any{"type": "RuntimeDefault"},
					},
					"containers": []any{map[string]any{
						"name": "computer", "image": spec.image,
						"ports":   []any{map[string]any{"name": "http", "containerPort": computerPort}},
						"envFrom": []any{map[string]any{"secretRef": map[string]any{"name": name}}},
						"env": []any{
							map[string]any{"name": "OPENAI_BASE_URL", "value": spec.modelBaseURL}, map[string]any{"name": "LLM_MODEL", "value": spec.model}, map[string]any{"name": "LLM_CONTEXT_LENGTH", "value": spec.contextLength},
							map[string]any{"name": "ANKRA_BASE_URL", "value": spec.ankraURL},
						},
						"securityContext": map[string]any{"allowPrivilegeEscalation": false, "capabilities": map[string]any{"drop": []any{"ALL"}}},
						"resources": map[string]any{
							"requests": map[string]any{"cpu": "250m", "memory": "512Mi"},
							"limits":   map[string]any{"cpu": "2", "memory": "2Gi"},
						},
						"volumeMounts":   []any{map[string]any{"name": "home", "mountPath": "/home/agent"}, map[string]any{"name": "shm", "mountPath": "/dev/shm"}},
						"startupProbe":   tcpProbe(2, 150),
						"readinessProbe": tcpProbe(10, 3),
						"livenessProbe":  tcpProbe(20, 3),
					}},
					"volumes": []any{
						map[string]any{"name": "home", "persistentVolumeClaim": map[string]any{"claimName": name}},
						map[string]any{"name": "shm", "emptyDir": map[string]any{"medium": "Memory", "sizeLimit": "256Mi"}},
					},
				},
			},
		},
	}
}

// rolledOut reports whether the agent's computer Deployment runs only pods of its latest spec. A Recreate rollout
// keeps the old pod answering for a moment after an apply, so its health check alone could pass against the old
// computer.
func (cluster *kubernetesCluster) rolledOut(ctx context.Context, agentID, namespace string) (bool, error) {
	response, sendError := cluster.request(ctx, http.MethodGet, "/apis/apps/v1/namespaces/"+namespace+"/deployments/"+computerName(agentID))
	if sendError != nil {
		return false, sendError
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return false, fmt.Errorf("reading deployment %s: %s", computerName(agentID), response.Status)
	}
	var deployment struct {
		Metadata struct {
			Generation int64 `json:"generation"`
		} `json:"metadata"`
		Status struct {
			ObservedGeneration int64 `json:"observedGeneration"`
			Replicas           int64 `json:"replicas"`
			UpdatedReplicas    int64 `json:"updatedReplicas"`
			AvailableReplicas  int64 `json:"availableReplicas"`
		} `json:"status"`
	}
	if decodeError := json.NewDecoder(response.Body).Decode(&deployment); decodeError != nil {
		return false, decodeError
	}
	status := deployment.Status
	return status.ObservedGeneration >= deployment.Metadata.Generation && status.UpdatedReplicas >= 1 &&
		status.Replicas == status.UpdatedReplicas && status.AvailableReplicas >= 1, nil
}

// waitForRollout polls until the computer runs only its latest spec or ctx ends. A warning Kubernetes recorded
// for the computer ends the wait early when it is final, and otherwise explains a timeout.
func (cluster *kubernetesCluster) waitForRollout(ctx context.Context, agentID, namespace string) error {
	lastWarning := ""
	// Event times have one-second precision and come from the API server's clock.
	since := time.Now().Add(-5 * time.Second)
	for {
		done, rolloutError := cluster.rolledOut(ctx, agentID, namespace)
		if rolloutError != nil {
			return rolloutError
		}
		if done {
			return nil
		}
		if warning, final := cluster.computerWarning(ctx, agentID, namespace, since); warning != "" {
			if final {
				return computerStartError{warning}
			}
			lastWarning = warning
		}
		select {
		case <-ctx.Done():
			if lastWarning != "" {
				return computerStartError{lastWarning}
			}
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// computerClaimSpec is the spec of a computer's home volume. Without a storage class it names none, so the cluster's
// default class provisions it: an empty storageClassName would ask for a statically provisioned volume instead.
func computerClaimSpec(spec computerSpec) map[string]any {
	claim := map[string]any{
		"accessModes": []any{"ReadWriteOnce"},
		"resources":   map[string]any{"requests": map[string]any{"storage": spec.storageSize}},
	}
	if spec.storageClass != "" {
		claim["storageClassName"] = spec.storageClass
	}
	return claim
}
