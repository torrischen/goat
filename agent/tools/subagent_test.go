package tools

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestSubAgentResultExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &SubAgentRegistry{agents: make(map[string]*SubAgentInfo)}
		register := func(id string) {
			r.Register(id, &SubAgentInfo{SubID: id, Status: SubAgentStatusRunning})
		}
		register("running")
		time.Sleep(2 * subAgentResultTTL)
		for _, status := range []SubAgentStatus{SubAgentStatusCompleted, SubAgentStatusFailed, SubAgentStatusCanceled} {
			register(string(status))
			r.Update(string(status), func(info *SubAgentInfo) { info.Status = status })
		}
		register("reused")
		r.Update("reused", func(info *SubAgentInfo) { info.Status = SubAgentStatusFailed })
		time.Sleep(subAgentResultTTL - time.Second)
		if got := len(r.List()); got != 5 {
			t.Fatalf("premature eviction: got %d entries, want 5", got)
		}
		register("reused")
		r.Update("reused", func(info *SubAgentInfo) { info.Status = SubAgentStatusCompleted })
		time.Sleep(time.Second)
		synctest.Wait()
		if got := len(r.List()); got != 2 {
			t.Fatalf("after expiry: got %d entries, want 2", got)
		}
		for _, id := range []string{"running", "reused"} {
			if _, ok := r.Get(id); !ok {
				t.Errorf("unexpected eviction of %s", id)
			}
		}
	})
}
