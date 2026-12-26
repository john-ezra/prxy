package thinking

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func installThinkingDebugHook(t *testing.T) *logtest.Hook {
	t.Helper()
	logger := log.StandardLogger()
	oldLevel := logger.GetLevel()
	oldHooks := logger.ReplaceHooks(make(log.LevelHooks))
	oldOut := logger.Out
	logger.SetLevel(log.DebugLevel)
	logger.SetOutput(io.Discard)
	hook := logtest.NewLocal(logger)
	t.Cleanup(func() {
		logger.SetLevel(oldLevel)
		logger.ReplaceHooks(oldHooks)
		logger.SetOutput(oldOut)
	})
	return hook
}

func TestNativeResponsesConfigUpdateAndClampLevelContextCarryRequestID(t *testing.T) {
	hook := installThinkingDebugHook(t)

	const reqID = "019b9281-thinking-update"
	ctx := util.WithRequestID(context.Background(), reqID)
	modelInfo := &registry.ModelInfo{
		ID:                         "codex-test-model",
		SupportConfigurationUpdate: true,
		Thinking: &registry.ThinkingSupport{
			Levels:         []string{"low", "high"},
			DynamicAllowed: false,
		},
	}
	// Only configuration_update carries "auto" so the validation log must come
	// from normalizeNativeResponsesEffortDocWithItems -> validateConfig(ctx, ...).
	body := []byte(`{"model":"codex-test-model","input":[{"type":"configuration_update","reasoning":{"effort":"auto"}}]}`)
	_, errApply := ApplyThinkingWithModelInfoAndSummaryContext(
		ctx,
		body,
		body,
		"codex-test-model",
		"codex",
		"codex",
		"codex",
		modelInfo,
		SummaryConfig{},
	)
	if errApply != nil {
		t.Fatalf("ApplyThinkingWithModelInfoAndSummaryContext error = %v", errApply)
	}

	clamped := ClampLevelContext(ctx, LevelMedium, modelInfo, "devin")
	if clamped != LevelLow {
		t.Fatalf("ClampLevelContext() = %q, want %q", clamped, LevelLow)
	}

	var sawAutoConvert, sawLevelClamp bool
	for _, entry := range hook.AllEntries() {
		if !strings.HasPrefix(entry.Message, "thinking:") {
			continue
		}
		if got := entry.Data["request_id"]; got != reqID {
			t.Errorf("thinking log %q missing request_id: got %v, want %q", entry.Message, got, reqID)
		}
		if strings.Contains(entry.Message, "mode converted") {
			sawAutoConvert = true
		}
		if strings.Contains(entry.Message, "level clamped") {
			sawLevelClamp = true
		}
	}
	if !sawAutoConvert {
		t.Error("expected mode converted debug log from native responses configuration_update validation")
	}
	if !sawLevelClamp {
		t.Error("expected level clamped debug log from ClampLevelContext / validate.go")
	}
}
