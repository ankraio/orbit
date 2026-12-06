package app

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Computers of member-owned agents are what open sign-up hands to the internet, so only MemberComputerLimit of them
// run at once, and one without chat, live screen or control activity for MemberIdle is stopped. Stopping keeps the
// computer's home volume; opening the agent again starts it. Administrators' computers are neither counted nor stopped.

const computersBusyMessage = "All demo computers are busy, try again later"

// claimMemberComputer records a member-owned computer as running, refusing a new one when the limit is reached. The
// caller holds s.mu.
func (s *Server) claimMemberComputer(agent Agent, now time.Time) bool {
	if agent.OwnerID == "" {
		return true
	}
	if _, running := s.memberComputers[agent.ID]; !running && len(s.memberComputers) >= s.cfg.MemberComputerLimit {
		return false
	}
	s.memberComputers[agent.ID] = now
	return true
}

// touchComputer records activity on an agent's computer, which keeps a member's computer from being stopped as idle.
func (s *Server) touchComputer(agentID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, running := s.memberComputers[agentID]; running {
		s.memberComputers[agentID] = time.Now()
	}
}

// claimIdleComputers takes the member computers idle for MemberIdle with no task running out of the running set, and
// marks each busy so that no chat or start begins while it is being stopped.
func (s *Server) claimIdleComputers(now time.Time) map[string]time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	idle := map[string]time.Time{}
	for agentID, lastActive := range s.memberComputers {
		lease := s.leases[agentID]
		_, running := s.runs[agentID]
		if now.Sub(lastActive) < s.cfg.MemberIdle || lease.Busy || running {
			continue
		}
		idle[agentID] = lastActive
		delete(s.memberComputers, agentID)
		lease.Busy = true
		s.leases[agentID] = lease
	}
	return idle
}

// reapIdleComputers stops every idle member computer. One that fails to stop goes back into the running set with its
// last activity, so the next pass tries again.
func (s *Server) reapIdleComputers(now time.Time) {
	for agentID, lastActive := range s.claimIdleComputers(now) {
		if stopError := s.stopIdleComputer(agentID); stopError != nil {
			logError(stopError)
			s.mu.Lock()
			s.memberComputers[agentID] = lastActive
			s.mu.Unlock()
		}
	}
}

func (s *Server) stopIdleComputer(agentID string) error {
	defer s.releaseStart(agentID)
	var agent Agent
	if s.store.Get("agents", agentID, &agent) != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if stopError := s.stopComputer(ctx, agent); stopError != nil {
		return stopError
	}
	agent.Status, agent.Error = "stopped", ""
	return s.store.Put("agents", agent.ID, agent)
}

// RunReaper stops idle member computers every minute until ctx ends; a MemberIdle of zero turns it off.
func (s *Server) RunReaper(ctx context.Context) {
	if s.cfg.MemberIdle <= 0 {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.reapIdleComputers(now)
		}
	}
}

// releaseFailedMemberComputer stops a member computer that did not come up, so it does not hold a place.
func (s *Server) releaseFailedMemberComputer(agent Agent) {
	if agent.OwnerID == "" {
		return
	}
	s.mu.Lock()
	delete(s.memberComputers, agent.ID)
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	logError(s.stopComputer(ctx, agent))
}

// seedMemberComputers counts member computers that were running before Orbit restarted, from now.
func (s *Server) seedMemberComputers(now time.Time) {
	for _, agent := range list[Agent](s.store, "agents") {
		if agent.OwnerID != "" && (agent.Status == "ready" || agent.Status == "starting") {
			s.memberComputers[agent.ID] = now
		}
	}
}

// stopRuntimeComputer stops the agent's computer in the configured runtime and keeps its home volume.
func (s *Server) stopRuntimeComputer(ctx context.Context, agent Agent) error {
	switch s.cfg.RuntimeMode {
	case "kubernetes":
		if s.kubernetes == nil {
			return fmt.Errorf("orbit cannot reach the cluster API to stop computer %s", agent.ID)
		}
		return s.kubernetes.stopComputer(ctx, agent.ID, s.cfg.RuntimeNamespace)
	case "docker":
		output, stopError := exec.CommandContext(ctx, "docker", "stop", "orbit-agent-"+agent.ID).CombinedOutput()
		if stopError != nil && !strings.Contains(string(output), "No such container") {
			return fmt.Errorf("stopping computer %s: %w: %s", agent.ID, stopError, strings.TrimSpace(string(output)))
		}
	}
	return nil
}

// stopComputer scales the agent's computer Deployment to zero. Starting the computer applies it again with one replica.
func (cluster *kubernetesCluster) stopComputer(ctx context.Context, agentID, namespace string) error {
	serviceAccountToken, tokenError := os.ReadFile(cluster.tokenFile)
	if tokenError != nil {
		return fmt.Errorf("reading the service account token: %w", tokenError)
	}
	path := "/apis/apps/v1/namespaces/" + namespace + "/deployments/" + computerName(agentID)
	request, requestError := http.NewRequestWithContext(ctx, http.MethodPatch, cluster.apiURL+path+"?fieldManager=orbit-reaper", bytes.NewReader([]byte(`{"spec":{"replicas":0}}`)))
	if requestError != nil {
		return requestError
	}
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(serviceAccountToken)))
	request.Header.Set("Content-Type", "application/merge-patch+json")
	request.Header.Set("Accept", "application/json")
	response, sendError := cluster.client.Do(request)
	if sendError != nil {
		return sendError
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 && response.StatusCode != http.StatusNotFound {
		return fmt.Errorf("stopping %s: %s", path, response.Status)
	}
	return nil
}
