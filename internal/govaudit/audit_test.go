package govaudit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JayveerPrajapati/kern/internal/domain"
	"github.com/JayveerPrajapati/kern/internal/flock"
	"github.com/JayveerPrajapati/kern/internal/storage"
)

// TestMain redirects the audit-chain HMAC secret to a temp dir for the whole
// package test run, so audit tests never create
// <UserHomeDir>/.kern/secrets/audit-chain.key on the developer's machine and the
// key is deterministic across tests (chains recorded in one test verify in
// the next).
func TestMain(m *testing.M) {
	orig := auditChainSecretPath
	dir, err := os.MkdirTemp("", "kern-audit-secret-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "audit TestMain: %v\n", err)
		os.Exit(1)
	}
	auditChainSecretPath = func() (string, error) {
		return filepath.Join(dir, "audit-chain.key"), nil
	}
	code := m.Run()
	auditChainSecretPath = orig
	resetAuditChainSecret()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// overrideAuditChainSecret redirects the audit-chain HMAC secret to a fresh
// temp dir and resets the package cache (mirrors overrideExecApprovalSecret
// in exec_test.go), so key-change tests are deterministic regardless of test
// order and never touch the real user config dir.
func overrideAuditChainSecret(t *testing.T) {
	t.Helper()
	secretDir := t.TempDir()
	orig := auditChainSecretPath
	auditChainSecretPath = func() (string, error) {
		return filepath.Join(secretDir, "audit-chain.key"), nil
	}
	resetAuditChainSecret()
	t.Cleanup(func() {
		auditChainSecretPath = orig
		resetAuditChainSecret()
	})
}

// resetAuditChainSecret clears the cached audit secret so the next
// computeAuditHash call re-resolves the (possibly redirected) path.
func resetAuditChainSecret() {
	auditChainSecretOnce = sync.Once{}
	auditChainSecretKey = nil
	auditChainSecretErr = nil
	auditChainSecretDegraded = sync.Once{}
}

func TestAuditChainSecretPathIsOutsideUserConfig(t *testing.T) {
	p, err := auditChainSecretPath()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		t.Skipf("user config dir unavailable: %v", err)
	}
	if strings.HasPrefix(p, cfg+string(os.PathSeparator)) {
		t.Fatalf("audit-chain key must not live under the user config tree: %s", p)
	}
}

func entry(id, agentID string) AuditEntry {
	return AuditEntry{ID: id, AgentID: agentID, Action: "write", Resource: "source",
		Risk: domain.Risk{Level: domain.RiskMedium}, Result: "allowed"}
}

func TestNewAuditLogEmpty(t *testing.T) {
	l := NewAuditLog()
	if got := l.All(); len(got) != 0 {
		t.Errorf("All() = %d entries, want 0", len(got))
	}
	if got := l.Filter("agent-1"); len(got) != 0 {
		t.Errorf("Filter() = %d entries, want 0", len(got))
	}
	if !l.VerifyChain() {
		t.Error("VerifyChain() = false for empty in-memory log, want true")
	}
}

func TestRecordAssignsIDAndTimestamp(t *testing.T) {
	l := NewAuditLog()
	l.Record(AuditEntry{AgentID: "a1", Action: "write", Resource: "source",
		Risk: domain.Risk{Level: domain.RiskMedium}, Result: "allowed"})
	all := l.All()
	if len(all) != 1 {
		t.Fatalf("All() = %d, want 1", len(all))
	}
	if all[0].ID == "" {
		t.Error("Record should assign an ID when absent")
	}
	if !strings.HasPrefix(all[0].ID, "audit-") {
		t.Errorf("assigned ID = %q, want audit- prefix", all[0].ID)
	}
	if all[0].Timestamp.IsZero() {
		t.Error("Record should assign a timestamp when absent")
	}
	if all[0].AgentID != "a1" {
		t.Errorf("AgentID = %q, want a1", all[0].AgentID)
	}
}

func TestRecordSequentialIDs(t *testing.T) {
	l := NewAuditLog()
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	all := l.All()
	if all[0].ID == all[1].ID {
		t.Error("sequential auto-assigned IDs should be distinct")
	}
}

func TestRecordPreservesProvidedFields(t *testing.T) {
	l := NewAuditLog()
	l.Record(AuditEntry{ID: "custom-id", AgentID: "a", Action: "drop", Resource: "database",
		Risk: domain.Risk{Level: domain.RiskCritical}, Approved: true, Result: "blocked"})
	got := l.All()[0]
	if got.ID != "custom-id" {
		t.Errorf("ID = %q, want custom-id", got.ID)
	}
	if !got.Approved || got.Result != "blocked" {
		t.Errorf("Approved/Result = %v/%q", got.Approved, got.Result)
	}
}

func TestAllPreservesOrder(t *testing.T) {
	l := NewAuditLog()
	l.Record(entry("1", "a"))
	l.Record(entry("2", "b"))
	l.Record(entry("3", "a"))
	all := l.All()
	if len(all) != 3 {
		t.Fatalf("All() = %d, want 3", len(all))
	}
	if all[0].ID != "1" || all[2].ID != "3" {
		t.Errorf("order = %q,%q,%q, want 1,2,3", all[0].ID, all[1].ID, all[2].ID)
	}
}

func TestFilterByAgent(t *testing.T) {
	l := NewAuditLog()
	l.Record(entry("1", "a"))
	l.Record(entry("2", "b"))
	l.Record(entry("3", "a"))
	filtered := l.Filter("a")
	if len(filtered) != 2 {
		t.Fatalf("Filter(a) = %d, want 2", len(filtered))
	}
	for _, e := range filtered {
		if e.AgentID != "a" {
			t.Errorf("Filter returned agent %q, want a", e.AgentID)
		}
	}
	// Empty filter returns all.
	if got := l.Filter(""); len(got) != 3 {
		t.Errorf("Filter(\"\") = %d, want 3", len(got))
	}
	// Unknown agent returns none (not an error).
	if got := l.Filter("ghost"); len(got) != 0 {
		t.Errorf("Filter(ghost) = %d, want 0", len(got))
	}
}

func TestVerifyChainIntactForMemoryOnly(t *testing.T) {
	l := NewAuditLog()
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	if !l.VerifyChain() {
		t.Error("VerifyChain() = false for in-memory-only log, want true")
	}
}

func TestPersistAndVerifyChain(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)

	l := NewAuditLog().WithStore(store)
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	l.Record(entry("", "c"))

	if !l.VerifyChain() {
		t.Fatal("VerifyChain() = false for intact persisted chain")
	}

	// Every entry must be persisted to the store.
	entries, err := store.List(context.Background())
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("store has %d entries, want 3", len(entries))
	}
	var loaded AuditEntry
	for _, e := range entries {
		if err := json.Unmarshal(e.Value, &loaded); err != nil {
			t.Fatalf("unmarshal %q: %v", e.Key, err)
		}
		if loaded.Hash == "" {
			t.Errorf("persisted entry %q has empty hash", e.Key)
		}
	}
}
func TestRecordParallelPersistsToStore(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	l := NewAuditLog().WithStore(store)
	// RecordParallel must persist exactly like Record: entries appended
	// through the lock-free path are crash-durable, not memory-only.
	for i := 0; i < 5; i++ {
		if root := l.RecordParallel(entry("", fmt.Sprintf("p%d", i))); root == "" {
			t.Fatal("expected non-empty Merkle root")
		}
	}
	entries, err := store.List(context.Background())
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("store has %d entries, want 5", len(entries))
	}
	for _, e := range entries {
		var loaded AuditEntry
		if err := json.Unmarshal(e.Value, &loaded); err != nil {
			t.Fatalf("unmarshal %q: %v", e.Key, err)
		}
		if loaded.Hash == "" {
			t.Errorf("persisted entry %q has empty hash", e.Key)
		}
	}
}
func TestTamperBreaksChain(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)

	l := NewAuditLog().WithStore(store)
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	l.Record(entry("", "c"))
	if !l.VerifyChain() {
		t.Fatal("chain should be intact before tampering")
	}

	// Tamper with the middle entry in memory; the chain must break. All()
	// returns a copy (no aliasing), so tamper via the internal slice.
	l.entries[1].AgentID = "evil-agent"
	if l.VerifyChain() {
		t.Error("VerifyChain() = true after tampering with an entry, want false")
	}
}

// TestVerifyChainLegacyValidationOutcomeHash reproduces the 2026-08-31
// transition window: a binary that persisted ValidationOutcome but did not
// yet include it in the hash chain wrote entries whose stored hashes use the
// legacy formula. VerifyChain must accept those entries (the legacy formula
// covered a strict subset of fields), while still catching tampering.
func TestVerifyChainLegacyValidationOutcomeHash(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)

	l := NewAuditLog().WithStore(store)
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	l.Record(entry("", "c"))
	if !l.VerifyChain() {
		t.Fatal("chain should be intact before rewriting entry 1's hash")
	}

	// Rewrite the FIRST entry's hash with the legacy formula, as the
	// in-transition binary would have persisted it (older formulas come
	// before newer ones in a real upgraded chain), and relink its
	// successors off the stored (legacy) hash — the chain after a
	// legacy-formula entry still links via stored hashes.
	l.entries[0].ValidationOutcome = &ValidationOutcome{Status: "WARN", ExitCode: 0,
		BlockedFiles: []string{"internal/app/platform.go"}, CorrelationID: "bp-1", Findings: 52}
	l.entries[0].Hash = computeAuditHashLegacy(l.entries[0], "")
	l.entries[1].Hash = computeAuditHash(l.entries[1], l.entries[0].Hash)
	l.entries[2].Hash = computeAuditHash(l.entries[2], l.entries[1].Hash)
	if !l.VerifyChain() {
		t.Fatal("VerifyChain() = false for legacy-formula entry with ValidationOutcome, want true")
	}

	// Tampering with the legacy entry's covered fields must still break.
	l.entries[0].AgentID = "evil-agent"
	if l.VerifyChain() {
		t.Error("VerifyChain() = true after tampering with legacy entry, want false")
	}
}

// TestVerifyChainRejectsFormatDowngrade pins the audit-downgrade fix: the
// plain and legacy formulas need no secret, so a keyed chain must not accept
// an unkeyed entry after a keyed one. Without the monotonic rule, a writer
// with store access could forge or splice entries that still "verify".
func TestVerifyChainRejectsFormatDowngrade(t *testing.T) {
	overrideAuditChainSecret(t)
	l := NewAuditLog().WithStore(storage.NewLocal(t.TempDir()))
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	if !l.VerifyChain() {
		t.Fatal("keyed chain must verify")
	}
	if got := l.ChainTierReport(); got.Keyed != 2 || got.Unkeyed() != 0 || got.Broken != 0 {
		t.Fatalf("tiers = %+v, want 2 keyed", got)
	}

	// Forge a third entry with the secret-free plain formula.
	forged := entry("", "forged")
	forged.Hash = computeAuditHashPlain(forged, l.entries[1].Hash)
	l.entries = append(l.entries, forged)
	if l.VerifyChain() {
		t.Fatal("VerifyChain() = true for a plain-formula entry after keyed entries, want false (downgrade)")
	}
	got := l.ChainTierReport()
	if got.Downgraded != 1 || got.Broken != 1 || got.Keyed != 2 {
		t.Fatalf("tiers = %+v, want 1 downgraded/broken and 2 keyed", got)
	}
}

// A chain that was entirely written before keys existed still verifies, but
// is reported as unkeyed so callers can say it only proves ordering.
func TestChainTierReportUnkeyedChain(t *testing.T) {
	overrideAuditChainSecret(t)
	l := NewAuditLog().WithStore(storage.NewLocal(t.TempDir()))
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	prev := ""
	for i := range l.entries {
		l.entries[i].Hash = computeAuditHashPlain(l.entries[i], prev)
		prev = l.entries[i].Hash
	}
	if !l.VerifyChain() {
		t.Fatal("pre-HMAC plain chain must still verify")
	}
	if got := l.ChainTierReport(); got.Plain != 2 || got.Keyed != 0 || got.Unkeyed() != 2 {
		t.Fatalf("tiers = %+v, want 2 plain / 0 keyed", got)
	}
}

// TestChainTierDowngradeExplainsBreak pins the NEW-5 discrimination: a
// chain whose ONLY breaks are entries written while the HMAC secret was
// unavailable (an environment-degraded server) is explained — Broken ==
// Downgraded — while any corruption beyond that keeps the tamper verdict.
func TestChainTierDowngradeExplainsBreak(t *testing.T) {
	overrideAuditChainSecret(t)
	l := NewAuditLog().WithStore(storage.NewLocal(t.TempDir()))
	l.Record(entry("", "keyed1"))
	l.Record(entry("", "keyed2"))
	if !l.VerifyChain() {
		t.Fatal("keyed chain must verify before the degraded write")
	}

	// Simulate the env-degraded server: the secret resolves to an error
	// (no $HOME), so the appended entry hashes plain.
	orig := auditChainSecretPath
	auditChainSecretPath = func() (string, error) {
		return "", fmt.Errorf("no home directory (simulated env -i)")
	}
	resetAuditChainSecret()
	l.Record(entry("", "degraded"))
	auditChainSecretPath = orig
	resetAuditChainSecret()

	got := l.ChainTierReport()
	if got.Broken != 1 || got.Downgraded != 1 || got.Keyed != 2 {
		t.Fatalf("tiers = %+v, want 1 broken/downgraded and 2 keyed", got)
	}
	if !got.DowngradeExplainsBreak() {
		t.Fatal("DowngradeExplainsBreak() = false for a purely degraded break, want true")
	}
	if brk, _ := l.VerifyChainReport(); brk != 2 {
		t.Fatalf("firstBroken = %d, want index 2 (the degraded entry)", brk)
	}

	// Genuine tampering keeps the loud verdict: corrupt a KEYED entry's
	// content after persisting — it verifies under neither formula, so the
	// break is not explained by any downgrade. (A plain-formula append after
	// keyed entries is indistinguishable from a degraded write by hash math
	// alone — that residual is the accepted Q2=A trade-off.)
	l.entries[0].Resource = "tampered"
	got = l.ChainTierReport()
	if got.DowngradeExplainsBreak() {
		t.Fatal("DowngradeExplainsBreak() = true for a corrupted keyed entry, want false")
	}
}

func TestStorageFailureTolerated(t *testing.T) {
	// WithStore(nil) keeps the log fully in-memory and functional.
	l := NewAuditLog().WithStore(nil)
	l.Record(entry("", "a"))
	if len(l.All()) != 1 {
		t.Fatalf("All() = %d, want 1", len(l.All()))
	}
	if !l.VerifyChain() {
		t.Error("VerifyChain() = false, want true")
	}
}

func TestReplay(t *testing.T) {
	t.Run("no_store_is_noop", func(t *testing.T) {
		l := NewAuditLog()
		n, err := l.Replay()
		if err != nil {
			t.Fatalf("Replay() error without a store: %v", err)
		}
		if n != 0 {
			t.Fatalf("Replay() = %d entries without a store, want 0", n)
		}
	})

	t.Run("replays_persisted_entries_and_verifies", func(t *testing.T) {
		dir := t.TempDir()
		store := storage.NewLocal(dir)
		// Simulate a prior process: record (persists with hashes), then build a
		// fresh log over the same store.
		first := NewAuditLog().WithStore(store)
		first.Record(entry("", "a"))
		first.Record(entry("", "b"))

		fresh := NewAuditLog().WithStore(store)
		n, err := fresh.Replay()
		if err != nil {
			t.Fatalf("Replay(): %v", err)
		}
		if n != 2 {
			t.Fatalf("Replay() = %d entries, want 2", n)
		}
		if !fresh.VerifyChain() {
			t.Fatal("VerifyChain() = false after replaying an intact persisted chain")
		}
		if got := fresh.All(); len(got) != 2 || got[0].Hash == "" {
			t.Fatalf("replayed entries carry no hashes: %+v", got)
		}
	})

	t.Run("tampered_persisted_file_breaks_chain_after_replay", func(t *testing.T) {
		dir := t.TempDir()
		store := storage.NewLocal(dir)
		first := NewAuditLog().WithStore(store)
		first.Record(entry("", "a"))
		first.Record(entry("", "b"))
		if !first.VerifyChain() {
			t.Fatal("chain should be intact before tampering")
		}

		// Tamper with the persisted first entry (the file itself, not memory).
		entries, err := store.List(context.Background())
		if err != nil {
			t.Fatalf("List(): %v", err)
		}
		tampered := false
		for _, e := range entries {
			if e.Key == "audit-audit-1" {
				var ent AuditEntry
				if err := json.Unmarshal(e.Value, &ent); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
				ent.AgentID = "evil-agent"
				raw, err := json.Marshal(ent)
				if err != nil {
					t.Fatalf("marshal: %v", err)
				}
				if err := store.Put(context.Background(), e.Key, raw); err != nil {
					t.Fatalf("Put tampered: %v", err)
				}
				tampered = true
			}
		}
		if !tampered {
			t.Fatal("tamper target audit-audit-1 not found in store")
		}

		fresh := NewAuditLog().WithStore(store)
		if _, err := fresh.Replay(); err != nil {
			t.Fatalf("Replay(): %v", err)
		}
		if fresh.VerifyChain() {
			t.Fatal("VerifyChain() = true after replaying a tampered persisted chain, want false")
		}
	})
}

func TestValidationOutcomeWireFormat(t *testing.T) {
	// Unmarshal a Blueprint-authored outcome (untagged-style keys).
	raw := `{"Status":"BLOCK","ExitCode":1,"BlockedFiles":["foo.go"],"CorrelationID":"c1","Findings":2}`
	var vo ValidationOutcome
	if err := json.Unmarshal([]byte(raw), &vo); err != nil {
		t.Fatalf("unmarshal ValidationOutcome: %v", err)
	}
	if vo.Status != "BLOCK" || vo.ExitCode != 1 || vo.CorrelationID != "c1" || vo.Findings != 2 {
		t.Errorf("unmarshaled ValidationOutcome = %+v", vo)
	}
	if len(vo.BlockedFiles) != 1 || vo.BlockedFiles[0] != "foo.go" {
		t.Errorf("BlockedFiles = %v, want [foo.go]", vo.BlockedFiles)
	}

	// Round trip through an AuditEntry (marshal then unmarshal).
	e := AuditEntry{
		ID: "a1", AgentID: "blueprint", Action: "commit", Resource: "/repo",
		Result: "BLOCK",
		ValidationOutcome: &ValidationOutcome{
			Status: "ERROR", ExitCode: 3, BlockedFiles: []string{"x.go"},
			CorrelationID: "c9", Findings: 3,
		},
	}
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("marshal AuditEntry: %v", err)
	}
	var back AuditEntry
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal AuditEntry: %v", err)
	}
	if back.ValidationOutcome == nil {
		t.Fatal("ValidationOutcome lost in AuditEntry round trip")
	}
	if back.ValidationOutcome.Status != "ERROR" || back.ValidationOutcome.CorrelationID != "c9" ||
		back.ValidationOutcome.ExitCode != 3 || back.ValidationOutcome.Findings != 3 {
		t.Errorf("round-tripped ValidationOutcome = %+v", back.ValidationOutcome)
	}

	// Legacy entries without the field parse to nil (backward compat).
	legacy := `{"ID":"a2","AgentID":"x","Action":"write","Resource":"source","Result":"allowed"}`
	var le AuditEntry
	if err := json.Unmarshal([]byte(legacy), &le); err != nil {
		t.Fatalf("unmarshal legacy entry: %v", err)
	}
	if le.ValidationOutcome != nil {
		t.Fatal("legacy entry should have nil ValidationOutcome")
	}

	// omitempty: a nil outcome does not appear in marshaled output.
	nilData, err := json.Marshal(AuditEntry{ID: "a3", AgentID: "x"})
	if err != nil {
		t.Fatalf("marshal nil-outcome entry: %v", err)
	}
	if strings.Contains(string(nilData), "ValidationOutcome") {
		t.Errorf("nil ValidationOutcome should be omitted (omitempty), got %s", nilData)
	}
}

// TestAppendExternalPersistsValidationOutcome: an external append carrying a
// validation outcome survives persist + replay with the field intact.
func TestAppendExternalPersistsValidationOutcome(t *testing.T) {
	store := storage.NewLocal(t.TempDir())
	l := NewAuditLog().WithStore(store)
	e := externalEntry()
	e.ValidationOutcome = &ValidationOutcome{
		Status: "BLOCK", ExitCode: 1, BlockedFiles: []string{"foo.go"},
		CorrelationID: "c1", Findings: 2,
	}
	if err := l.AppendExternal(e); err != nil {
		t.Fatalf("AppendExternal: %v", err)
	}
	if !l.VerifyChain() {
		t.Fatal("VerifyChain() = false after external append with ValidationOutcome")
	}

	fresh := NewAuditLog().WithStore(store)
	if _, err := fresh.Replay(); err != nil {
		t.Fatalf("Replay(): %v", err)
	}
	all := fresh.All()
	if len(all) != 1 {
		t.Fatalf("All() = %d entries, want 1", len(all))
	}
	vo := all[0].ValidationOutcome
	if vo == nil {
		t.Fatal("ValidationOutcome lost across persist + replay")
	}
	if vo.Status != "BLOCK" || len(vo.BlockedFiles) != 1 || vo.BlockedFiles[0] != "foo.go" || vo.CorrelationID != "c1" {
		t.Errorf("replayed ValidationOutcome = %+v", vo)
	}
}

func TestAuditLogPersistsToStore(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)

	l := NewAuditLog().WithStore(store)
	entry := AuditEntry{AgentID: "a1", Action: "write", Resource: "source", Risk: domain.Risk{Level: domain.RiskMedium}, Result: "allowed"}
	l.Record(entry)
	if len(l.All()) != 1 {
		t.Fatalf("All() = %d, want 1", len(l.All()))
	}

	// A new AuditLog over the same store must see the entry persisted by the
	// first instance.
	entries, err := store.List(context.Background())
	if err != nil {
		t.Fatalf("List() error: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("List() = %d entries, want 1", len(entries))
	}
	var loaded AuditEntry
	if err := json.Unmarshal(entries[0].Value, &loaded); err != nil {
		t.Fatalf("unmarshal persisted entry: %v", err)
	}
	if loaded.ID == "" {
		t.Error("persisted entry has empty ID")
	}
	if loaded.AgentID != "a1" {
		t.Errorf("persisted AgentID = %q, want a1", loaded.AgentID)
	}
	if loaded.Hash == "" {
		t.Error("persisted entry has empty hash")
	}
}

func TestAuditLogHashChain(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)

	l := NewAuditLog().WithStore(store)
	l.Record(AuditEntry{AgentID: "a", Action: "write", Resource: "f1", Result: "allowed"})
	l.Record(AuditEntry{AgentID: "b", Action: "drop", Resource: "t", Result: "denied"})
	l.Record(AuditEntry{AgentID: "c", Action: "read", Resource: "s", Result: "allowed"})

	if !l.VerifyChain() {
		t.Fatal("VerifyChain() = false, want true for intact chain")
	}

	// Tamper with an entry in memory and verify the chain breaks. All() returns
	// a copy (no aliasing), so tamper via the internal slice.
	l.entries[1].AgentID = "evil-agent"
	if l.VerifyChain() {
		t.Error("VerifyChain() = true after tampering with an entry, want false")
	}
}

func TestAuditLogInMemoryBackwardCompat(t *testing.T) {
	l := NewAuditLog() // no store
	l.Record(AuditEntry{ID: "x", AgentID: "a", Result: "allowed"})
	l.Record(AuditEntry{ID: "y", AgentID: "b", Result: "denied"})
	if len(l.All()) != 2 {
		t.Fatalf("All() = %d, want 2", len(l.All()))
	}
	if got := l.Filter("a"); len(got) != 1 {
		t.Errorf("Filter(a) = %d, want 1", len(got))
	}
	if !l.VerifyChain() {
		t.Error("VerifyChain() = false for in-memory-only log, want true")
	}
}

// TestReplayNumericOrder verifies that replayed entries are restored in
// numeric audit sequence (write order), not store key order. The store lists
// keys lexically ("audit-audit-1", "audit-audit-10", ...), which would
// scramble the tamper chain for any log with 10+ entries; Replay must sort by
// the numeric sequence so VerifyChain passes after a fresh process replays.
func TestReplayNumericOrder(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)

	first := NewAuditLog().WithStore(store)
	for i := 1; i <= 15; i++ {
		first.Record(entry("", fmt.Sprintf("agent-%d", i)))
	}
	if !first.VerifyChain() {
		t.Fatal("chain must verify in memory before replay")
	}

	fresh := NewAuditLog().WithStore(store)
	n, err := fresh.Replay()
	if err != nil {
		t.Fatalf("Replay(): %v", err)
	}
	if n != 15 {
		t.Fatalf("Replay() = %d entries, want 15", n)
	}
	if !fresh.VerifyChain() {
		t.Fatal("chain must verify after replay in numeric order")
	}
}

// TestVerifyChainReport classifies chain breaks: -1/nil firstBroken for an
// intact chain, the tampered entry's index with a positive verified count for
// genuine tampering (the rest of the chain still verifies via stored hashes),
// and firstBroken=0 with verified=0 when nothing verifies — the signature of
// entries written by an older kern version with a different hash format.
func TestVerifyChainReport(t *testing.T) {
	t.Run("intact_chain", func(t *testing.T) {
		l := NewAuditLog()
		l.Record(entry("", "a"))
		l.Record(entry("", "b"))
		brk, verified := l.VerifyChainReport()
		if brk != -1 || verified != 2 {
			t.Fatalf("VerifyChainReport() = (%d, %d), want (-1, 2)", brk, verified)
		}
		if !l.VerifyChain() {
			t.Fatal("VerifyChain() = false for intact chain, want true")
		}
	})

	t.Run("tampered_middle_entry_reports_its_index", func(t *testing.T) {
		dir := t.TempDir()
		store := storage.NewLocal(dir)
		l := NewAuditLog().WithStore(store)
		l.Record(entry("", "a"))
		l.Record(entry("", "b"))
		l.Record(entry("", "c"))
		// Tamper with the second entry (index 1): rewrite its stored value
		// with different content but keep its stored hash.
		orig := l.All()[1]
		orig.AgentID = "tampered"
		data, err := json.Marshal(orig)
		if err != nil {
			t.Fatalf("marshal tampered entry: %v", err)
		}
		if err := store.Put(context.Background(), "audit-"+orig.ID, data); err != nil {
			t.Fatalf("Put tampered entry: %v", err)
		}
		// A fresh process replays the tampered value from the store.
		fresh := NewAuditLog().WithStore(store)
		if _, err := fresh.Replay(); err != nil {
			t.Fatalf("Replay(): %v", err)
		}
		brk, verified := fresh.VerifyChainReport()
		if brk != 1 || verified != 2 {
			t.Fatalf("VerifyChainReport() = (%d, %d) after tampering entry 1, want (1, 2)", brk, verified)
		}
		if fresh.VerifyChain() {
			t.Fatal("VerifyChain() = true after tampering, want false")
		}
	})

	t.Run("all_unverifiable_is_legacy_signature", func(t *testing.T) {
		dir := t.TempDir()
		store := storage.NewLocal(dir)
		l := NewAuditLog().WithStore(store)
		l.Record(entry("", "a"))
		l.Record(entry("", "b"))
		// Rewrite both persisted entries with an alien hash, as an older kern
		// version with a different hash format would have written.
		for _, e := range l.All() {
			e.Hash = "0000000000000000000000000000000000000000000000000000000000000000"
			data, err := json.Marshal(e)
			if err != nil {
				t.Fatalf("marshal legacy entry: %v", err)
			}
			if err := store.Put(context.Background(), "audit-"+e.ID, data); err != nil {
				t.Fatalf("Put legacy entry: %v", err)
			}
		}
		fresh := NewAuditLog().WithStore(store)
		if _, err := fresh.Replay(); err != nil {
			t.Fatalf("Replay(): %v", err)
		}
		brk, verified := fresh.VerifyChainReport()
		if brk != 0 || verified != 0 {
			t.Fatalf("VerifyChainReport() = (%d, %d) for legacy entries, want (0, 0)", brk, verified)
		}
	})
}

// --- Cross-process writer fix: tail-accurate, locked writes ---

// TestStaleHeadChainsFromPersistedTail is the regression test for the
// concurrent-writer bug: process B holds an in-memory chain head from an
// older tail; when process A appends entries in between, B's next write must
// re-read the TRUE persisted tail and chain from it, not from its stale head.
func TestStaleHeadChainsFromPersistedTail(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	lock := filepath.Join(dir, ".lock")

	A := NewAuditLog().WithStore(store).WithLockPath(lock)
	A.Record(entry("", "a"))
	A.Record(entry("", "b"))

	B := NewAuditLog().WithStore(store).WithLockPath(lock)
	if _, err := B.Replay(); err != nil {
		t.Fatalf("B.Replay(): %v", err)
	}

	A.Record(entry("", "c"))
	B.Record(entry("", "d"))

	C := NewAuditLog().WithStore(store)
	if _, err := C.Replay(); err != nil {
		t.Fatalf("C.Replay(): %v", err)
	}
	brk, verified := C.VerifyChainReport()
	if brk != -1 || verified != 4 {
		t.Fatalf("VerifyChainReport() = (%d, %d), want (-1, 4)", brk, verified)
	}
}

// TestAppendExternalStaleHead covers the Blueprint path: a fresh process that
// skipped Replay() appends onto a chain that another process extended in the
// meantime — the append must chain from the persisted tail, not an empty or
// stale head.
func TestAppendExternalStaleHead(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	lock := filepath.Join(dir, ".lock")

	A := NewAuditLog().WithStore(store).WithLockPath(lock)
	A.Record(entry("", "a"))
	A.Record(entry("", "b"))

	// Fresh-process path: build a log over the same store+lock but do NOT
	// Replay() before the append.
	B := NewAuditLog().WithStore(store).WithLockPath(lock)
	A.Record(entry("", "c"))
	if err := B.AppendExternal(entry("", "d")); err != nil {
		t.Fatalf("AppendExternal: %v", err)
	}

	C := NewAuditLog().WithStore(store)
	if _, err := C.Replay(); err != nil {
		t.Fatalf("C.Replay(): %v", err)
	}
	brk, verified := C.VerifyChainReport()
	if brk != -1 || verified != 4 {
		t.Fatalf("VerifyChainReport() = (%d, %d), want (-1, 4)", brk, verified)
	}
}

// TestConcurrentWritersKeepChainIntact hammers the store with two logs (as
// two processes would) writing interleaved entries; the flock + tail re-read
// must keep every entry on one contiguous chain with no ID overwrites.
func TestConcurrentWritersKeepChainIntact(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	lock := filepath.Join(dir, ".lock")

	A := NewAuditLog().WithStore(store).WithLockPath(lock)
	B := NewAuditLog().WithStore(store).WithLockPath(lock)

	var wg sync.WaitGroup
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func(useB bool) {
			defer wg.Done()
			log := A
			if useB {
				log = B
			}
			for i := 0; i < 15; i++ {
				log.Record(entry("", "agent-x"))
			}
		}(g == 1)
	}
	wg.Wait()

	fresh := NewAuditLog().WithStore(store)
	if _, err := fresh.Replay(); err != nil {
		t.Fatalf("Replay(): %v", err)
	}
	brk, verified := fresh.VerifyChainReport()
	if brk != -1 || verified != 30 {
		t.Fatalf("VerifyChainReport() = (%d, %d), want (-1, 30)", brk, verified)
	}
	if got := len(fresh.All()); got != 30 {
		t.Fatalf("len(All()) = %d, want 30 (no ID overwrites)", got)
	}
}

// TestRepairChainRechainsFromFirstBroken: RepairChain recomputes chain-link
// hashes from the first broken entry onward, preserving entry content.
func TestRepairChainRechainsFromFirstBroken(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	lock := filepath.Join(dir, ".lock")

	l := NewAuditLog().WithStore(store).WithLockPath(lock)
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	l.Record(entry("", "c"))

	// Corrupt the middle entry's stored hash in the persisted file.
	corrupted := l.All()[1]
	corrupted.Hash = strings.Repeat("0", 64)
	data, err := json.Marshal(corrupted)
	if err != nil {
		t.Fatalf("marshal corrupted entry: %v", err)
	}
	if err := store.Put(context.Background(), "audit-"+corrupted.ID, data); err != nil {
		t.Fatalf("Put corrupted entry: %v", err)
	}

	fresh := NewAuditLog().WithStore(store)
	if _, err := fresh.Replay(); err != nil {
		t.Fatalf("Replay(): %v", err)
	}
	brk, _ := fresh.VerifyChainReport()
	if brk != 1 {
		t.Fatalf("VerifyChainReport() firstBroken = %d, want 1", brk)
	}

	n, err := fresh.RepairChain()
	if err != nil {
		t.Fatalf("RepairChain(): %v", err)
	}
	if n < 1 {
		t.Fatalf("RepairChain() = %d, want >= 1", n)
	}

	// A fresh log now verifies the whole chain, and entry content is
	// preserved — only the chain-link Hash differs from the corrupted value.
	// The self-auditing repair appends one "audit.repair" record, so the
	// repaired log holds 4 entries (3 re-chained + 1 repair record).
	repaired := NewAuditLog().WithStore(store)
	if _, err := repaired.Replay(); err != nil {
		t.Fatalf("Replay(): %v", err)
	}
	brk, verified := repaired.VerifyChainReport()
	if brk != -1 || verified != 4 {
		t.Fatalf("after repair VerifyChainReport() = (%d, %d), want (-1, 4)", brk, verified)
	}
	orig := l.All()
	got := repaired.All()
	if len(got) != len(orig)+1 {
		t.Fatalf("entry count = %d, want %d (original %d + 1 audit.repair record)", len(got), len(orig)+1, len(orig))
	}
	for i := range orig {
		if got[i].ID != orig[i].ID ||
			!got[i].Timestamp.Equal(orig[i].Timestamp) ||
			got[i].AgentID != orig[i].AgentID ||
			got[i].Action != orig[i].Action ||
			got[i].Result != orig[i].Result {
			t.Fatalf("entry %d content changed by repair: %+v vs %+v", i, got[i], orig[i])
		}
		if got[i].Hash == "" {
			t.Fatalf("entry %d has empty hash after repair", i)
		}
	}
	if last := got[len(got)-1]; last.Action != "audit.repair" {
		t.Fatalf("last entry must be the audit.repair record, got Action %q", last.Action)
	}
}

// TestLegacyNoLockPathStillWorks: a log without WithLockPath still re-reads
// the persisted tail before each write and chains correctly (backward compat,
// single-writer safe).
func TestLegacyNoLockPathStillWorks(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)

	l := NewAuditLog().WithStore(store) // no lock path
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	l.Record(entry("", "c"))

	fresh := NewAuditLog().WithStore(store)
	if _, err := fresh.Replay(); err != nil {
		t.Fatalf("Replay(): %v", err)
	}
	brk, verified := fresh.VerifyChainReport()
	if brk != -1 || verified != 3 {
		t.Fatalf("VerifyChainReport() = (%d, %d), want (-1, 3)", brk, verified)
	}
}

// TestLegacyToChainContinuation: entries written via a LocalStore-backed
// AuditLog (legacy per-key files) are continued by a NewLog-backed AuditLog
// over the same directory — a fresh process — which Records more entries via
// the chain.jsonl append path. The chain must verify across the boundary and
// the "audit-N" IDs must continue without restart.
func TestLegacyToChainContinuation(t *testing.T) {
	dir := t.TempDir()

	// Phase 1: an older writer persisted to per-key files (LocalStore).
	legacy := storage.NewLocal(dir)
	l1 := NewAuditLog().WithStore(legacy)
	l1.Record(entry("", "a"))
	l1.Record(entry("", "b"))
	l1.Record(entry("", "c"))

	// Phase 2: a fresh process over the append-only chain store, same dir.
	chained := storage.NewLog(dir)
	l2 := NewAuditLog().WithStore(chained)
	if n, err := l2.Replay(); err != nil {
		t.Fatalf("Replay(): %v", err)
	} else if n != 3 {
		t.Fatalf("Replay() = %d entries, want 3 (legacy files must be read)", n)
	}
	l2.Record(entry("", "d"))
	l2.Record(entry("", "e"))

	all := l2.All()
	if len(all) != 5 {
		t.Fatalf("All() = %d entries, want 5", len(all))
	}
	if got := all[3].ID; got != "audit-4" {
		t.Errorf("entry 4 ID = %q, want audit-4 (sequence must continue)", got)
	}
	if got := all[4].ID; got != "audit-5" {
		t.Errorf("entry 5 ID = %q, want audit-5 (sequence must continue)", got)
	}
	brk, verified := l2.VerifyChainReport()
	if brk != -1 || verified != 5 {
		t.Fatalf("VerifyChainReport() = (%d, %d), want (-1, 5) across legacy → chain.jsonl boundary", brk, verified)
	}

	// On disk: the 3 legacy files remain and chain.jsonl holds the 2 new
	// entries as JSON lines.
	if fi, err := os.Stat(filepath.Join(dir, "audit-audit-3.json")); err != nil || fi.IsDir() {
		t.Errorf("legacy file audit-audit-3.json missing after migration: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "chain.jsonl"))
	if err != nil {
		t.Fatalf("read chain.jsonl: %v", err)
	}
	if got := strings.Count(string(data), "\n"); got != 2 {
		t.Errorf("chain.jsonl has %d lines, want 2", got)
	}
	entries, err := chained.List(context.Background())
	if err != nil {
		t.Fatalf("List(): %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("store has %d entries, want 5 (3 legacy + 2 chain)", len(entries))
	}
}

// TestFreshLogChainsFromChainTail: a fresh AuditLog over a NewLog store that
// skips Replay() still chains its first write from the TRUE persisted tail
// via LastEntry — the same stale-head-writer guarantee the full re-list gave,
// now through the O(1) fast path.
func TestFreshLogChainsFromChainTail(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLog(dir)

	l1 := NewAuditLog().WithStore(store)
	l1.Record(entry("", "a"))
	l1.Record(entry("", "b"))

	// Fresh process, no Replay: the first write must continue the persisted
	// sequence and chain from the persisted tail hash.
	l2 := NewAuditLog().WithStore(store)
	l2.Record(entry("", "c"))
	all := l2.All()
	if len(all) != 1 {
		t.Fatalf("All() = %d entries, want 1", len(all))
	}
	if got := all[0].ID; got != "audit-3" {
		t.Errorf("ID = %q, want audit-3 (continuation without Replay)", got)
	}

	// A third log replays everything and must verify the whole chain.
	l3 := NewAuditLog().WithStore(store)
	if _, err := l3.Replay(); err != nil {
		t.Fatalf("Replay(): %v", err)
	}
	brk, verified := l3.VerifyChainReport()
	if brk != -1 || verified != 3 {
		t.Fatalf("VerifyChainReport() = (%d, %d), want (-1, 3) across fresh-writer boundary", brk, verified)
	}
}

func TestMerkleTreeParallelAuditLogging(t *testing.T) {
	log := NewAuditLog()

	// Simulate 10 parallel agents concurrently recording audit entries
	const numAgents = 10
	const entriesPerAgent = 20
	var wg sync.WaitGroup
	wg.Add(numAgents)

	for a := 0; a < numAgents; a++ {
		agentID := fmt.Sprintf("agent-%d", a)
		go func(ag string) {
			defer wg.Done()
			for i := 0; i < entriesPerAgent; i++ {
				e := AuditEntry{
					AgentID:  ag,
					Action:   "tool_call",
					Resource: fmt.Sprintf("resource-%d", i),
					Risk:     domain.Risk{Level: domain.RiskLow},
					Result:   "allowed",
					TaskID:   "task-parallel",
				}
				root := log.RecordParallel(e)
				if root == "" {
					t.Errorf("expected non-empty Merkle root")
				}
			}
		}(agentID)
	}
	wg.Wait()

	all := log.All()
	if len(all) != numAgents*entriesPerAgent {
		t.Fatalf("expected %d entries, got %d", numAgents*entriesPerAgent, len(all))
	}

	// Verify Merkle tree root integrity
	if !log.VerifyMerkle() {
		t.Fatal("VerifyMerkle() = false for parallel-recorded entries, want true")
	}

	root := log.MerkleRoot()
	if root == "" {
		t.Fatal("expected valid Merkle root")
	}

	// Tamper test: tamper with one entry and verify integrity check fails
	tampered := NewAuditLog()
	for _, e := range all {
		tampered.Record(e)
	}
	if !tampered.VerifyMerkle() {
		t.Fatal("expected untampered log to verify")
	}
	// Tamper with one entry
	tampered.entries[5].Action = "tampered_action"
	if tampered.VerifyMerkle() {
		t.Fatal("expected tampered log to fail VerifyMerkle()")
	}
}

func BenchmarkRecordParallelContention(b *testing.B) {
	log := NewAuditLog()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			e := AuditEntry{
				AgentID:  "bench-agent",
				Action:   "tool_call",
				Resource: "bench-res",
				Risk:     domain.Risk{Level: domain.RiskLow},
				Result:   "allowed",
			}
			log.RecordParallel(e)
		}
	})
}

// TestAuditRetentionCapAndCounters verifies the B8 retention fix: the
// in-memory log is capped at maxAuditEntries while lifetime counters keep
// the true totals (so the web console's governance metrics stay O(1) and
// correct even after trimming).
func TestAuditRetentionCapAndCounters(t *testing.T) {
	l := NewAuditLog()
	for i := 0; i < maxAuditEntries+2500; i++ {
		switch i % 3 {
		case 0:
			l.Record(AuditEntry{Action: "write", Result: "blocked"})
		case 1:
			l.Record(AuditEntry{Action: "write", Result: "approved"})
		default:
			l.Record(AuditEntry{Action: "write", Result: "allowed"})
		}
	}
	if got := l.Len(); got != maxAuditEntries {
		t.Errorf("Len() = %d; want the retention cap %d", got, maxAuditEntries)
	}
	if got := l.TotalRecords(); got != int64(maxAuditEntries+2500) {
		t.Errorf("TotalRecords() = %d; want %d (lifetime, not the capped view)", got, maxAuditEntries+2500)
	}
	// blocked: every 3rd of the total → floor((7500+2)/3)... exact split of 7500: i%3==0 → 2500.
	if got := l.BlocksCount(); got != 2500 {
		t.Errorf("BlocksCount() = %d; want 2500", got)
	}
	if got := l.OverridesCount(); got != 2500 {
		t.Errorf("OverridesCount() = %d; want 2500", got)
	}
	// The most recent entries survive; the oldest were trimmed.
	all := l.All()
	if len(all) == 0 || all[len(all)-1].ID == "" {
		t.Error("recent entries must survive the trim")
	}
}

// TestAuditHashNilOutcomeMatchesPlainFormat pins the hash-format invariant
// after the HMAC change: the PLAIN formula (the pre-HMAC computeAuditHash)
// still byte-matches the legacy formula for nil-ValidationOutcome entries
// (a nil outcome contributes nothing to the serialization), and still
// differs from the legacy formula once a ValidationOutcome is present (the
// clause is covered). The live computeAuditHash is HMAC-SHA256, covered
// separately in TestAuditHashHMACKeyed.
func TestAuditHashNilOutcomeMatchesPlainFormat(t *testing.T) {
	e := entry("", "x")
	if got, want := computeAuditHashPlain(e, "prev"), legacyAuditHash(e, "prev"); got != want {
		t.Errorf("nil-ValidationOutcome plain hash = %s, want legacy format %s", got, want)
	}
	e.ValidationOutcome = &ValidationOutcome{Status: "BLOCK", ExitCode: 1, BlockedFiles: []string{"a.go"}, CorrelationID: "c1", Findings: 2}
	if got, want := computeAuditHashPlain(e, "prev"), legacyAuditHash(e, "prev"); got == want {
		t.Error("plain hash with ValidationOutcome equals the legacy hash, want different")
	}
}

// TestAuditHashHMACKeyed locks the HMAC keying: computeAuditHash must differ
// from both plain formulas, carry the hex-SHA-256 shape, and change when the
// secret changes — an attacker who can rewrite the audit store but does not
// hold the out-of-workspace secret cannot recompute the chain.
func TestAuditHashHMACKeyed(t *testing.T) {
	e := entry("", "x")
	hmacHash := computeAuditHash(e, "prev")
	if hmacHash == computeAuditHashPlain(e, "prev") {
		t.Error("computeAuditHash must differ from the plain formula (HMAC keying)")
	}
	if hmacHash == computeAuditHashLegacy(e, "prev") {
		t.Error("computeAuditHash must differ from the legacy formula")
	}
	if len(hmacHash) != sha256.Size*2 {
		t.Errorf("computeAuditHash length = %d, want %d hex chars", len(hmacHash), sha256.Size*2)
	}
	// A different secret must produce a different hash (keyed, not static).
	overrideAuditChainSecret(t)
	if got := computeAuditHash(e, "prev"); got == hmacHash {
		t.Error("hash must change when the secret changes (keyed HMAC)")
	}
}

// TestAuditHashDegradesToPlainWithoutSecret: when the HMAC secret cannot be
// loaded (read-only user config dir, sandbox), computeAuditHash must fall
// back to the plain formula — the audit log must not lose entries over an
// unavailable key — and a chain written in degraded mode must still verify
// (the plain fallback in VerifyChainReport covers it).
func TestAuditHashDegradesToPlainWithoutSecret(t *testing.T) {
	orig := auditChainSecretPath
	auditChainSecretPath = func() (string, error) { return "", errors.New("secret unavailable") }
	resetAuditChainSecret()
	t.Cleanup(func() {
		auditChainSecretPath = orig
		resetAuditChainSecret()
	})

	e := entry("", "x")
	if got, want := computeAuditHash(e, "prev"), computeAuditHashPlain(e, "prev"); got != want {
		t.Errorf("without the secret computeAuditHash = %s, want plain fallback %s", got, want)
	}

	// A persisted chain written in degraded mode must still verify.
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	l := NewAuditLog().WithStore(store)
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	if !l.VerifyChain() {
		t.Error("VerifyChain() = false for a degraded-mode (plain) chain, want true")
	}
}

// TestVerifyChainPlainPreHMACChain: a chain persisted entirely with the
// pre-HMAC plain formula — exactly what the immediately preceding binaries
// wrote (ValidationOutcome folded in, no key) — must still verify, and
// tampering with it must still break the chain.
func TestVerifyChainPlainPreHMACChain(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	l := NewAuditLog().WithStore(store)
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	l.Record(entry("", "c"))
	if !l.VerifyChain() {
		t.Fatal("chain should verify before rewriting")
	}

	// Rewrite all three hashes with the pre-HMAC plain formula, as the
	// current binary would have persisted them before the HMAC change. All()
	// returns a copy (no aliasing), so mutate the internal slice directly.
	prev := ""
	for i := range l.entries {
		l.entries[i].Hash = computeAuditHashPlain(l.entries[i], prev)
		prev = l.entries[i].Hash
	}
	if !l.VerifyChain() {
		t.Fatal("pre-HMAC plain chain must still verify (backward compat)")
	}
	// Tampering with a plain-format entry must still break the chain.
	l.entries[1].AgentID = "evil-agent"
	if l.VerifyChain() {
		t.Error("tampered pre-HMAC chain must not verify")
	}
}

func legacyAuditHash(e AuditEntry, prevHash string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%s|%s|%s|%s|%v|%v|%v|%s|%s", prevHash, e.ID, e.AgentID, e.Action, e.Resource, e.Timestamp.UnixNano(), e.Risk, e.Approved, e.Result, e.TaskID)
	return hex.EncodeToString(h.Sum(nil))
}

// TestTamperBreaksChainForValidationOutcome: the tamper chain must cover
// ValidationOutcome — modifying it in a persisted entry must break
// VerifyChain (it did not before A10).
func TestTamperBreaksChainForValidationOutcome(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	l := NewAuditLog().WithStore(store)
	e := externalEntry()
	e.ValidationOutcome = &ValidationOutcome{Status: "BLOCK", ExitCode: 1, BlockedFiles: []string{"a.go"}, CorrelationID: "c1", Findings: 2}
	if err := l.AppendExternal(e); err != nil {
		t.Fatalf("AppendExternal: %v", err)
	}
	if !l.VerifyChain() {
		t.Fatal("chain with a ValidationOutcome should verify intact")
	}
	all := l.All()
	all[0].ValidationOutcome.Status = "PASS"
	if l.VerifyChain() {
		t.Error("VerifyChain() = true after tampering with ValidationOutcome, want false")
	}
}

// TestRepairChainLogStoreNoDuplicates: repairing a LogStore-backed log (the
// production store since the mixed LocalStore→LogStore window) must rewrite
// the store atomically. A per-entry Put would APPEND a new chain line per
// repaired key without removing the prior line, leaving duplicate entries
// that break every later chain walk — the 2026-09-02 race-repair regression.
func TestRepairChainLogStoreNoDuplicates(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLog(dir)
	lock := filepath.Join(dir, ".lock")

	l := NewAuditLog().WithStore(store).WithLockPath(lock)
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	l.Record(entry("", "c"))
	l.Record(entry("", "d"))

	// Corrupt the second entry's stored hash in the persisted store.
	corrupted := l.All()[1]
	corrupted.Hash = strings.Repeat("0", 64)
	data, err := json.Marshal(corrupted)
	if err != nil {
		t.Fatalf("marshal corrupted entry: %v", err)
	}
	if err := store.Put(context.Background(), "audit-"+corrupted.ID, data); err != nil {
		t.Fatalf("Put corrupted entry: %v", err)
	}

	fresh := NewAuditLog().WithStore(store).WithLockPath(lock)
	if _, err := fresh.Replay(); err != nil {
		t.Fatalf("Replay(): %v", err)
	}
	n, err := fresh.RepairChain()
	if err != nil {
		t.Fatalf("RepairChain(): %v", err)
	}
	if n < 1 {
		t.Fatalf("RepairChain() = %d, want >= 1", n)
	}

	// The repaired store must hold exactly one entry per key and verify.
	// The self-auditing repair appends one "audit.repair" record, so the
	// repaired log holds 5 entries (4 re-chained + 1 repair record).
	check := NewAuditLog().WithStore(storage.NewLog(dir))
	if _, err := check.Replay(); err != nil {
		t.Fatalf("Replay(): %v", err)
	}
	if got := len(check.All()); got != 5 {
		t.Fatalf("after repair, log holds %d entries, want 5 (4 + 1 audit.repair record, no duplicates)", got)
	}
	if brk, verified := check.VerifyChainReport(); brk != -1 || verified != 5 {
		t.Fatalf("VerifyChainReport() = (%d, %d), want (-1, 5)", brk, verified)
	}

	// Recording a new entry after repair must chain cleanly off the repaired
	// head (no orphaned appends from a stale in-memory chain).
	check.Record(entry("", "e"))
	check2 := NewAuditLog().WithStore(storage.NewLog(dir))
	if _, err := check2.Replay(); err != nil {
		t.Fatalf("Replay() after post-repair record: %v", err)
	}
	if brk, verified := check2.VerifyChainReport(); brk != -1 || verified != 6 {
		t.Fatalf("post-repair record: VerifyChainReport() = (%d, %d), want (-1, 6)", brk, verified)
	}
}

// TestRecordRecordParallelUniqueIDs is the race-targeted regression for the
// split ID authority: Record minted "audit-N" IDs via l.seq++ under mu while
// RecordParallel minted them via the lock-free atomic nextSeq — two
// authorities that could hand out the SAME ID, invalidating VerifyChain.
// Both must now allocate through nextSeq, the single authority, so a mix of
// concurrent Record + RecordParallel calls yields only unique IDs. Run under
// -race this also proves no data race on the shared sequence state.
func TestRecordRecordParallelUniqueIDs(t *testing.T) {
	l := NewAuditLog()
	const goroutines = 8
	const perGoroutine = 50

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				e := AuditEntry{
					AgentID:  fmt.Sprintf("g%d", g),
					Action:   "write",
					Resource: "source",
					Risk:     domain.Risk{Level: domain.RiskLow},
					Result:   "allowed",
				}
				if g%2 == 0 {
					l.Record(e)
				} else {
					l.RecordParallel(e)
				}
			}
		}(g)
	}
	wg.Wait()

	all := l.All()
	if len(all) != goroutines*perGoroutine {
		t.Fatalf("All() = %d entries, want %d", len(all), goroutines*perGoroutine)
	}
	seen := map[string]bool{}
	for _, e := range all {
		if e.ID == "" {
			t.Fatal("entry with empty ID")
		}
		if !strings.HasPrefix(e.ID, "audit-") {
			t.Fatalf("ID %q lacks audit- prefix", e.ID)
		}
		if seen[e.ID] {
			t.Fatalf("colliding audit ID %q minted by Record/RecordParallel", e.ID)
		}
		seen[e.ID] = true
	}
}

// TestAllFilterDoNotAliasBackingSlice: All() and Filter() must return copies,
// not the log's internal backing slice — noteResultAndTrimLocked rewrites the
// backing array in place on trim, so an aliased caller would observe shifted
// entries, and mutating a returned slice must never corrupt the log.
func TestAllFilterDoNotAliasBackingSlice(t *testing.T) {
	l := NewAuditLog()
	for i := 0; i < 5; i++ {
		l.Record(entry(fmt.Sprintf("%d", i), "a"))
	}

	// Mutating an All() result must not affect the log.
	got := l.All()
	got[0].ID = "tampered"
	got[2].AgentID = "evil"
	if l.All()[0].ID != "0" || l.All()[2].AgentID != "a" {
		t.Error("mutating an All() result corrupted the log")
	}

	// Same for the empty-agent Filter(), which returns every entry.
	f := l.Filter("")
	if len(f) != 5 {
		t.Fatalf("Filter(\"\") = %d entries, want 5", len(f))
	}
	f[1].ID = "tampered"
	if l.All()[1].ID != "1" {
		t.Error("mutating a Filter(\"\") result corrupted the log")
	}

	// The aliasing regression: hold an All() view, then push the log past the
	// retention cap so the trim rewrites the backing array in place. With the
	// old aliasing the held view would show the trimmed window; with the
	// clone fix it keeps its original entries.
	big := NewAuditLog()
	for i := 0; i < 10; i++ {
		big.Record(entry(fmt.Sprintf("orig-%d", i), "a"))
	}
	held := big.All()
	for i := 0; i < maxAuditEntries+10; i++ {
		big.Record(entry("", "a"))
	}
	if len(held) != 10 {
		t.Fatalf("held All() view = %d entries, want 10 (stable across trim)", len(held))
	}
	if held[0].ID != "orig-0" || held[9].ID != "orig-9" {
		t.Errorf("held All() view shifted by trim: %q..%q", held[0].ID, held[9].ID)
	}
}

// TestIntegrityMode covers the exported IntegrityMode() report: "hmac" when
// the out-of-workspace secret resolves, "plain" when it does not and hashes
// degrade to plain SHA-256 (the mode `kern audit` warns about).
func TestIntegrityMode(t *testing.T) {
	t.Run("hmac_when_secret_available", func(t *testing.T) {
		overrideAuditChainSecret(t)
		if got := NewAuditLog().IntegrityMode(); got != "hmac" {
			t.Errorf("IntegrityMode() = %q, want hmac", got)
		}
	})

	t.Run("plain_when_secret_unavailable", func(t *testing.T) {
		orig := auditChainSecretPath
		auditChainSecretPath = func() (string, error) { return "", errors.New("secret unavailable") }
		resetAuditChainSecret()
		t.Cleanup(func() {
			auditChainSecretPath = orig
			resetAuditChainSecret()
		})
		if got := NewAuditLog().IntegrityMode(); got != "plain" {
			t.Errorf("IntegrityMode() = %q, want plain", got)
		}
	})
}

// --- In-process lock serialization (rapid sequential calls) ---

// TestSequentialPersistedAppendsNoLockWarning pins the same-process lock
// contention fix: N sequential appends to a lock-protected store within ONE
// process must never emit the "could not be acquired" warning — sequential
// calls must not contend with themselves. The in-process writer mutex
// serializes the flock lifecycle so the bounded retries and the warning are
// reserved for genuine cross-process contention or lock unavailability.
func TestSequentialPersistedAppendsNoLockWarning(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	lock := filepath.Join(dir, ".lock")
	l := NewAuditLog().WithStore(store).WithLockPath(lock)

	var buf strings.Builder
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	auditLockWarnOnce = sync.Once{}

	for i := 0; i < 10; i++ {
		l.Record(entry("", "agent-seq"))
	}
	if got := buf.String(); strings.Contains(got, "could not be acquired") {
		t.Fatalf("sequential same-process appends emitted the lock warning:\n%s", got)
	}
	brk, verified := l.VerifyChainReport()
	if brk != -1 || verified != 10 {
		t.Fatalf("VerifyChainReport() = (%d, %d) after sequential appends, want (-1, 10)", brk, verified)
	}
}

// TestAuditLockMissingDirAutoCreatedAndLocked pins the 5.5 fix: a lock path
// whose parent directory does not exist must be SELF-HEALED (the audit dir is
// MkdirAll'd before acquisition) and the write must happen UNDER the lock —
// the old behavior logged "proceeding unlocked" and wrote the chain unlocked,
// explicitly permitting tamper-evident-chain forks. After the fix the dir and
// lock file exist, no lock warning fires, and the chain verifies end-to-end
// from a fresh process.
func TestAuditLockMissingDirAutoCreatedAndLocked(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	lock := filepath.Join(dir, "missing-dir", ".lock") // parent dir does not exist
	l := NewAuditLog().WithStore(store).WithLockPath(lock)

	var buf strings.Builder
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	auditLockWarnOnce = sync.Once{}

	l.Record(entry("", "agent-locked"))
	if got := buf.String(); strings.Contains(got, "could not be acquired") || strings.Contains(got, "proceeding unlocked") {
		t.Fatalf("lock warning fired for a self-healing missing dir:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "missing-dir")); err != nil {
		t.Fatalf("lock parent dir not auto-created: %v", err)
	}
	if _, err := os.Stat(lock); err != nil {
		t.Fatalf("lock file not created: %v", err)
	}
	if len(l.All()) != 1 {
		t.Fatalf("entry lost: %d entries", len(l.All()))
	}
	// A fresh process must replay one contiguous, verified chain.
	fresh := NewAuditLog().WithStore(store)
	if _, err := fresh.Replay(); err != nil {
		t.Fatalf("Replay: %v", err)
	}
	brk, verified := fresh.VerifyChainReport()
	if brk != -1 || verified != 1 {
		t.Fatalf("VerifyChainReport() = (%d, %d), want (-1, 1)", brk, verified)
	}
}

// TestAuditLockUnacquirableFailsClosed pins the 5.5 fail-closed contract: a
// lock that cannot be acquired at all (its parent path is a regular file, so
// even MkdirAll cannot create it) must NEVER degrade the chain to an
// unlocked write. AppendExternal returns the error and leaves the in-memory
// log untouched; the Record path drops the entry with the loss counted and
// sidecar-marked (surfaced by `kern doctor`) — a governance write failing
// loudly beats an unlocked chain. The old behavior logged "proceeding
// unlocked" and wrote the chain unlocked.
func TestAuditLockUnacquirableFailsClosed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // redirect the dropped-audit sidecar

	dir := t.TempDir()
	store := storage.NewLocal(dir)
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("occupied"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(blocker, ".lock") // parent is a regular file: unacquirable

	// AppendExternal must fail loudly and not touch the in-memory log.
	l := NewAuditLog().WithStore(store).WithLockPath(lock)
	err := l.AppendExternal(entry("", "agent-blocked"))
	if err == nil {
		t.Fatal("AppendExternal must fail when the audit lock cannot be acquired, got nil")
	}
	if !strings.Contains(err.Error(), "audit lock") {
		t.Errorf("error should name the audit lock, got: %v", err)
	}
	if l.Len() != 0 {
		t.Errorf("AppendExternal mutated the in-memory log on lock failure: %d entries", l.Len())
	}

	// The Record path must drop loudly (sidecar) instead of writing unlocked.
	var buf strings.Builder
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	auditLockWarnOnce = sync.Once{}

	r := NewAuditLog().WithStore(store).WithLockPath(lock)
	r.Record(entry("", "agent-dropped"))
	if got := buf.String(); strings.Contains(got, "proceeding unlocked") {
		t.Fatalf("fail-open log line still emitted:\n%s", got)
	}
	if got := r.Dropped(); got != 1 {
		t.Fatalf("Dropped() = %d, want 1 (a lock-failed entry must be counted as dropped)", got)
	}
	if len(r.All()) != 1 {
		t.Fatalf("in-memory entry count = %d, want 1 (a drop must not lose the in-memory entry)", len(r.All()))
	}
	sidecar, err := os.ReadFile(filepath.Join(home, ".kern", "audit", "dropped.jsonl"))
	if err != nil {
		t.Fatalf("dropped-audit sidecar not written: %v", err)
	}
	if n := strings.Count(string(sidecar), "\n"); n != 1 {
		t.Fatalf("sidecar has %d lines, want 1", n)
	}

	// The persisted chain must be untouched: nothing was written unlocked.
	fresh := NewAuditLog().WithStore(store)
	if _, err := fresh.Replay(); err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if got := len(fresh.All()); got != 0 {
		t.Fatalf("persisted chain has %d entries after lock failure, want 0 (no unlocked write)", got)
	}
}

// TestRepairChainLockUnacquirableFailsClosed pins the H5 repair fail-closed
// contract: RepairChain must REFUSE to run when the audit lock cannot be
// acquired — an unlocked repair could fork the tamper-evident chain (a fork
// is indistinguishable from tampering), and the explicit-user-request repair
// path must not be the place the fail-closed discipline is relaxed. The
// corrupted chain must be left untouched so a later (locked) repair still
// works.
func TestRepairChainLockUnacquirableFailsClosed(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	goodLock := filepath.Join(dir, ".goodlock")
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("occupied"), 0o644); err != nil {
		t.Fatal(err)
	}
	badLock := filepath.Join(blocker, ".lock") // parent is a regular file: unacquirable

	// Record with a WORKING lock so the entries persist; the unacquirable
	// lock is only in play for the repair attempt.
	l := NewAuditLog().WithStore(store).WithLockPath(goodLock)
	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	if got := len(l.All()); got != 2 {
		t.Fatalf("recorded entries = %d, want 2", got)
	}

	// Corrupt the middle entry's stored hash in the persisted file.
	corrupted := l.All()[1]
	corrupted.Hash = strings.Repeat("0", 64)
	data, err := json.Marshal(corrupted)
	if err != nil {
		t.Fatalf("marshal corrupted entry: %v", err)
	}
	if err := store.Put(context.Background(), "audit-"+corrupted.ID, data); err != nil {
		t.Fatalf("Put corrupted entry: %v", err)
	}

	// RepairChain must refuse to run unlocked and return an error.
	fresh := NewAuditLog().WithStore(store).WithLockPath(badLock)
	if _, err := fresh.Replay(); err != nil {
		t.Fatalf("Replay(): %v", err)
	}
	n, err := fresh.RepairChain()
	if err == nil {
		t.Fatal("RepairChain must fail when the audit lock cannot be acquired, got nil")
	}
	if !strings.Contains(err.Error(), "audit lock") {
		t.Errorf("error should name the audit lock, got: %v", err)
	}
	if n != 0 {
		t.Fatalf("RepairChain() = %d, want 0 (no entries re-chained on lock failure)", n)
	}

	// The corrupted chain must be untouched: the break is still detected.
	check := NewAuditLog().WithStore(store)
	if _, err := check.Replay(); err != nil {
		t.Fatalf("Replay(): %v", err)
	}
	if brk, _ := check.VerifyChainReport(); brk != 1 {
		t.Fatalf("VerifyChainReport() firstBroken = %d, want 1 (corruption preserved for a later locked repair)", brk)
	}
}

// TestAppendExternalFailsBoundedWhenLockHeld locks the bounded-lock contract:
// when another holder owns the audit flock, AppendExternal must return an
// error within the bounded retry budget instead of blocking indefinitely on
// the lock. The decision being recorded is already durable elsewhere (the
// approval is in .kern/approvals.json before this append runs), so failing
// loudly is correct — the skipped chain link is repairable via
// `kern audit repair`, and an indefinite block is never acceptable.
func TestAppendExternalFailsBoundedWhenLockHeld(t *testing.T) {
	root := t.TempDir()
	auditDir := filepath.Join(root, ".kern", "audit")
	if err := os.MkdirAll(auditDir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	lockPath := filepath.Join(auditDir, ".lock")

	// Hold the audit lock externally (a second open description in this
	// process contends exactly like another process — see flock.TryLock).
	holder, err := flock.TryLock(lockPath)
	if err != nil {
		t.Fatalf("hold audit lock: %v", err)
	}
	defer func() { _ = flock.Release(holder) }()

	l := NewAuditLog().
		WithStore(storage.NewLog(auditDir)).
		WithLockPath(lockPath)

	start := time.Now()
	err = l.AppendExternal(AuditEntry{AgentID: "test", Action: "append", Resource: "x", Result: "blocked"})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("AppendExternal must fail when the audit lock is held, got nil")
	}
	if !strings.Contains(err.Error(), "audit lock") {
		t.Errorf("error should name the audit lock, got: %v", err)
	}
	// The in-memory log must be untouched: the failure precedes any append.
	if l.Len() != 0 {
		t.Errorf("AppendExternal mutated the in-memory log on lock failure: %d entries", l.Len())
	}
	// The bounded budget (auditLockRetries × auditLockRetrySleep ≈ 150ms)
	// resolves far faster; a generous 5s ceiling proves FAILED-not-hung.
	if elapsed > 5*time.Second {
		t.Fatalf("AppendExternal blocked for %s — the lock retry must be bounded", elapsed)
	}
}

// TestPersistFailureCountsDroppedAndMarksSidecar pins the dropped-entry
// contract: a store-write failure must not crash Record, must be counted in
// Dropped(), and must leave a durable marker in the global sidecar
// (~/.kern/audit/dropped.jsonl) so `kern doctor` can surface the loss.
func TestPersistFailureCountsDroppedAndMarksSidecar(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// A store rooted under a regular FILE fails every Put (the path can
	// never become a directory) — the canonical persistence failure.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("occupied"), 0o644); err != nil {
		t.Fatal(err)
	}
	l := NewAuditLog().WithStore(storage.NewLog(filepath.Join(blocker, "audit")))
	l.Record(AuditEntry{Action: "tool_call", Resource: "kern_search"})
	if got := l.Dropped(); got != 1 {
		t.Fatalf("Dropped() = %d, want 1 (a failed store write must be counted as dropped)", got)
	}
	sidecar, err := os.ReadFile(filepath.Join(home, ".kern", "audit", "dropped.jsonl"))
	if err != nil {
		t.Fatalf("dropped-audit sidecar not written: %v", err)
	}
	if n := strings.Count(string(sidecar), "\n"); n != 1 {
		t.Fatalf("sidecar has %d lines, want 1", n)
	}
	var m struct {
		Action   string `json:"action"`
		Resource string `json:"resource"`
	}
	if err := json.Unmarshal([]byte(strings.TrimRight(string(sidecar), "\n")), &m); err != nil {
		t.Fatalf("sidecar line is not JSON: %v", err)
	}
	if m.Action != "tool_call" || m.Resource != "kern_search" {
		t.Fatalf("sidecar marker = %+v, want action tool_call / resource kern_search", m)
	}
	// The in-memory log stays usable: the entry survives the failed persist.
	if got := len(l.All()); got != 1 {
		t.Fatalf("in-memory entry count = %d, want 1 (a drop must not lose the in-memory entry)", got)
	}
}

// TestAuditMirrorSurvivesRootWipe pins the out-of-repo mirror: every entry
// persisted to the project store is appended (best-effort) to the mirror
// JSONL, so wiping the repository root — including its .kern/audit —
// leaves the forensic copy intact and parseable.
func TestAuditMirrorSurvivesRootWipe(t *testing.T) {
	root := t.TempDir()
	mirror := filepath.Join(t.TempDir(), "survivor", "mirror.jsonl")
	auditDir := filepath.Join(root, ".kern", "audit")
	l := NewAuditLog().
		WithStore(storage.NewLog(auditDir)).
		WithLockPath(filepath.Join(auditDir, ".lock")).
		WithMirror(mirror)
	for i := 0; i < 3; i++ {
		l.Record(AuditEntry{AgentID: "probe", Action: "probe", Resource: fmt.Sprintf("res-%d", i), Result: "allowed", Timestamp: time.Now()})
	}
	// Approve/reject decisions persist via AppendExternal — the mirror must
	// cover that write path too, not just Record/persist.
	if err := l.AppendExternal(AuditEntry{AgentID: "cli-user", Action: "approve", Resource: "appr-test", Result: "approved", Timestamp: time.Now()}); err != nil {
		t.Fatalf("AppendExternal: %v", err)
	}
	// Wipe the repo root (audit store included) — the mirror must survive.
	if err := os.RemoveAll(root); err != nil {
		t.Fatalf("wipe: %v", err)
	}
	data, err := os.ReadFile(mirror)
	if err != nil {
		t.Fatalf("mirror must survive the root wipe: %v", err)
	}
	var ids []string
	for _, ln := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if ln == "" {
			continue
		}
		var e AuditEntry
		if err := json.Unmarshal([]byte(ln), &e); err != nil {
			t.Fatalf("mirror line not parseable JSON: %v (%q)", err, ln)
		}
		ids = append(ids, e.ID)
	}
	if len(ids) != 4 {
		t.Fatalf("mirror line count = %d, want 4 (3 Record + 1 AppendExternal; got %v)", len(ids), ids)
	}
}

// TestMirrorForStableAndDisableable pins MirrorFor: the path is stable for
// the same absolute audit dir, distinct across projects, and empty when the
// operator disables the feature or the home cannot be resolved.
func TestMirrorForStableAndDisableable(t *testing.T) {
	base := t.TempDir()
	orig := auditMirrorDir
	auditMirrorDir = func() (string, error) { return base, nil }
	t.Cleanup(func() { auditMirrorDir = orig })

	// Under go test the mirror is force-disabled unless KERN_AUDIT_MIRROR=1
	// (test TempDir stores must not mint mirror files in the real home).
	t.Setenv("KERN_AUDIT_MIRROR", "1")
	a := MirrorFor("/repo/x/.kern/audit")
	b := MirrorFor("/repo/x/.kern/audit")
	c := MirrorFor("/repo/y/.kern/audit")
	if a == "" || a != b {
		t.Fatalf("MirrorFor must be stable, got %q vs %q", a, b)
	}
	if a == c {
		t.Fatalf("distinct projects must map to distinct mirrors (%q)", a)
	}
	if !strings.HasPrefix(a, base) {
		t.Fatalf("mirror must live under the configured base, got %q", a)
	}
	// Disabled via env: empty path, WithMirror no-ops.
	t.Setenv("KERN_AUDIT_MIRROR", "")
	if got := MirrorFor("/repo/x/.kern/audit"); got != "" {
		t.Fatalf("unset env under go test must disable the mirror (testing guard), got %q", got)
	}
	t.Setenv("KERN_AUDIT_MIRROR", "0")
	if got := MirrorFor("/repo/x/.kern/audit"); got != "" {
		t.Fatalf("KERN_AUDIT_MIRROR=0 must disable the mirror, got %q", got)
	}
	// Unresolvable home: empty path, never a panic.
	auditMirrorDir = func() (string, error) { return "", errors.New("no home") }
	if got := MirrorFor("/repo/x/.kern/audit"); got != "" {
		t.Fatalf("unresolvable home must disable the mirror, got %q", got)
	}
}

// DurationMs (latency-visibility L3) follows the Principal conditional-clause
// pattern: a set value is folded into the chain-hash framing so it is
// tamper-evident, while a zero value contributes NOTHING — the serialized
// bytes stay identical to the legacy format, so chains written by older
// binaries still verify. This pins both properties.
func TestAuditChainDurationMsClause(t *testing.T) {
	base := AuditEntry{ID: "audit-1", AgentID: "a", Action: "tool_call", Resource: "kern_exec", Result: "allowed"}
	withDur := base
	withDur.DurationMs = 3412

	var b bytes.Buffer
	writeAuditChainFields(&b, base, "prevhash")
	legacy := b.String()

	b.Reset()
	writeAuditChainFields(&b, withDur, "prevhash")
	withClause := b.String()

	if withClause != legacy+"|3412" {
		t.Fatalf("DurationMs clause wrong:\nwith = %q\nwant = %q", withClause, legacy+"|3412")
	}
	// The two entries hash differently (field is tamper-covered)...
	if computeAuditHashPlain(base, "prevhash") == computeAuditHashPlain(withDur, "prevhash") {
		t.Fatal("DurationMs must change the chain hash")
	}
	// ...and a zero DurationMs hashes exactly like a legacy entry (no field).
	zero := base
	zero.DurationMs = 0
	if computeAuditHashPlain(zero, "prevhash") != computeAuditHashPlain(base, "prevhash") {
		t.Fatal("zero DurationMs must hash byte-identically to legacy")
	}
}
