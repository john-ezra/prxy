package auth

import (
	"testing"
)

func TestConductorLifecycleExecutorRegistrationNormalizesCase(t *testing.T) {
	t.Parallel()

	m := NewManager(nil, nil, nil)
	first := &replaceAwareExecutor{id: "  MixedCaseProvider  "}

	rev1 := m.RegisterExecutorWithRevision(first)
	if rev1 != 1 {
		t.Fatalf("expected initial revision 1, got %d", rev1)
	}
	if got := m.ExecutorRevision("MixedCaseProvider"); got != 1 {
		t.Fatalf("expected ExecutorRevision(mixed-case) == 1, got %d", got)
	}
	if got := m.ExecutorRevision("mixedcaseprovider"); got != 1 {
		t.Fatalf("expected ExecutorRevision(lowercase) == 1, got %d", got)
	}
	if exec, ok := m.Executor("mixedcaseprovider"); !ok || exec != first {
		t.Fatalf("expected Executor(lowercase) to return registered executor, ok=%v exec=%v", ok, exec)
	}
	if exec, ok := m.Executor("MixedCaseProvider"); !ok || exec != first {
		t.Fatalf("expected Executor(mixed-case) to return registered executor, ok=%v exec=%v", ok, exec)
	}

	second := &replaceAwareExecutor{id: "mixedcaseprovider"}
	rev2 := m.RegisterExecutorWithRevision(second)
	if rev2 != 2 {
		t.Fatalf("expected replacement revision 2, got %d", rev2)
	}
	if got := m.ExecutorRevision("MixedCaseProvider"); got != 2 {
		t.Fatalf("expected ExecutorRevision after replacement == 2, got %d", got)
	}
	if closed := first.ClosedSessionIDs(); len(closed) != 1 || closed[0] != CloseAllExecutionSessionsID {
		t.Fatalf("expected replaced mixed-case executor sessions closed once, got %v", closed)
	}

	m.UnregisterExecutor("MixedCaseProvider")
	if _, ok := m.Executor("mixedcaseprovider"); ok {
		t.Fatalf("expected Executor(lowercase) to be unregistered")
	}
	if _, ok := m.Executor("MixedCaseProvider"); ok {
		t.Fatalf("expected Executor(mixed-case) to be unregistered")
	}
	if got := m.ExecutorRevision("mixedcaseprovider"); got != 3 {
		t.Fatalf("expected ExecutorRevision after unregister == 3, got %d", got)
	}
}
