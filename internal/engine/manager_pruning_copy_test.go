package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
)

// TestPruningCopiesOnlyAfterRemoval preserves order and the original slice across successful and failed cleanup. TestPruningCopiesOnlyAfterRemoval 验证成功或失败清理均保留原切片，并保持剩余条目顺序。
func TestPruningCopiesOnlyAfterRemoval(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		drop   []int
		scoped bool
		failAt int
	}{
		{"all alive", nil, false, -1},
		{"first", []int{0}, false, -1},
		{"middle", []int{1}, false, -1},
		{"last", []int{3}, false, -1},
		{"consecutive", []int{1, 2}, false, -1},
		{"all", []int{0, 1, 2, 3}, false, -1},
		{"scoped", []int{0, 1, 3}, true, -1},
		{"out of scope only", []int{1}, true, -1},
		{"error after removal", []int{0}, false, 2},
		{"error before removal", []int{3}, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestManager(t, func(cfg *config.Config) {
				cfg.IsConcurrent = true
				cfg.IsShare = false
				cfg.MaxLoginCount = config.NoLimit
			})
			const loginID = "pruning-copy"
			var tokens []string
			for _, device := range []string{"web", "mobile", "web", "web"} {
				token, err := m.Login(ctx, loginID, device)
				if err != nil {
					t.Fatal(err)
				}
				tokens = append(tokens, token)
			}
			sess, err := m.getSession(ctx, loginID)
			if err != nil {
				t.Fatal(err)
			}
			original := sess.TerminalInfos
			snapshot := append([]TerminalInfo(nil), original...)
			dropped := make(map[int]bool)
			for _, index := range tc.drop {
				dropped[index] = true
				if err := m.storage.Delete(ctx, m.getTokenKey(tokens[index])); err != nil {
					t.Fatal(err)
				}
			}
			observed := &retirementCostStorage{Storage: m.storage, gets: make(map[string]int), sessionKey: m.getSessionKey(loginID)}
			if tc.failAt >= 0 {
				observed.failGetKey = m.getTokenKey(tokens[tc.failAt])
			}
			m.storage = observed
			var matches func(TerminalInfo) bool
			if tc.scoped {
				matches = func(terminal TerminalInfo) bool { return terminal.Device == "web" }
			}
			unlock := m.lockLoginWrite(loginID)
			destroyed, timedOut, err := m.pruneExpiredTerminals(ctx, sess, matches)
			unlock()
			if !reflect.DeepEqual(original, snapshot) || observed.sessionWrites != 0 || len(timedOut) != 0 {
				t.Fatal("cleanup mutated the source slice, persisted Session, or emitted timeout records for natural expiry")
			}
			if tc.failAt >= 0 {
				if !errors.Is(err, derror.ErrStorageUnavailable) || destroyed || !reflect.DeepEqual(sess.TerminalInfos, snapshot) || &sess.TerminalInfos[0] != &original[0] {
					t.Fatalf("failed cleanup changed the original list: destroyed=%v error=%v", destroyed, err)
				}
				return
			}
			var want []TerminalInfo
			for i, terminal := range snapshot {
				if !dropped[i] || tc.scoped && terminal.Device != "web" {
					want = append(want, terminal)
				}
			}
			if err != nil || destroyed != (len(want) == 0) || !reflect.DeepEqual(sess.TerminalInfos, want) {
				t.Fatalf("cleanup = %+v, destroyed=%v error=%v, want %+v", sess.TerminalInfos, destroyed, err, want)
			}
			if len(want) == len(snapshot) && &sess.TerminalInfos[0] != &original[0] {
				t.Fatal("unchanged cleanup replaced the original slice")
			}
			if tc.scoped && observed.gets[m.getTokenKey(tokens[1])] != 0 {
				t.Fatal("scoped cleanup read an unrelated terminal")
			}
		})
	}
}

// TestPruningUnmatchedScopeAllocatesNoCandidateList isolates list allocation from storage and decoding costs. TestPruningUnmatchedScopeAllocatesNoCandidateList 隔离存储与解码成本，验证无匹配作用域不分配候选列表。
func TestPruningUnmatchedScopeAllocatesNoCandidateList(t *testing.T) {
	m := newTestManager(t, nil)
	sess := &Session{LoginID: "unmatched", TerminalInfos: make([]TerminalInfo, 256)}
	for i := range sess.TerminalInfos {
		sess.TerminalInfos[i].Device = "mobile"
	}
	ctx := context.Background()
	matches := func(terminal TerminalInfo) bool { return terminal.Device == "web" }
	allocations := testing.AllocsPerRun(100, func() {
		destroyed, timedOut, err := m.pruneExpiredTerminals(ctx, sess, matches)
		if destroyed || len(timedOut) != 0 || err != nil {
			t.Fatal("unmatched cleanup changed state")
		}
	})
	if allocations != 0 {
		t.Fatalf("unmatched cleanup allocations = %v, want 0", allocations)
	}
}
