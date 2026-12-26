//go:build cgo && (linux || darwin || freebsd)

package pluginhost

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func fixtureClient(tb testing.TB, flag string) pluginClient {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "bench"+pluginExtension(runtime.GOOS))
	if out, e := exec.Command("cc", "-shared", "-fPIC", "-D"+flag, "testdata/v2_fixture/plugin.c", "-o", path).CombinedOutput(); e != nil {
		tb.Fatal(e, string(out))
	}
	c, e := (dynamicLibraryLoader{}).Open(pluginFile{ID: "bench", Path: path}, New())
	if e != nil {
		tb.Fatal(e)
	}
	g := newGuardedPluginClient(c)
	tb.Cleanup(g.Shutdown)
	return g
}
func TestV2NativeParity(t *testing.T) {
	for _, flag := range []string{"ONLY_LEGACY", "DUAL", "ONLY_BINARY"} {
		c := fixtureClient(t, flag)
		if usesV2(c) != (flag != "ONLY_LEGACY") {
			t.Fatal(flag)
		}
		r, ok, e := callPluginLifecycleRegistration(context.Background(), c, "plugin.register", rpcLifecycleRequest{SchemaVersion: 16})
		if e != nil || !ok || !r.Capabilities.RequestTranslator {
			t.Fatal(flag, r, ok, e)
		}
		{
			src := []byte{0, 255, 1}
			out, err := callPlugin[pluginapi.PayloadResponse](context.Background(), c, "request.translate", pluginapi.RequestTransformRequest{Body: src})
			if err != nil || !bytes.Equal(src, out.Body) {
				t.Fatal(err, out)
			}
		}
	}
}
func TestV2NativeRewriteAndCallback(t *testing.T) {
	for _, flag := range []string{"ONLY_LEGACY", "DUAL"} {
		c := fixtureClient(t, flag)
		body := make([]byte, 1024)
		out, err := callPlugin[pluginapi.PayloadResponse](context.Background(), c, "request.normalize", pluginapi.RequestTransformRequest{Body: body})
		if err != nil || len(out.Body) != len(body) || out.Body[0] != 64 || body[0] != 0 {
			t.Fatal(flag, err)
		}
		reverse := reverseFixture(t, c)
		reverse(t)
	}
}
func reverseFixture(tb testing.TB, c pluginClient) func(testing.TB) {
	client := c.(*guardedPluginClient).inner.(*dynamicLibraryClient)
	host := client.host
	in := make(chan handlers.ModelExecutionChunk, 1)
	id := host.modelStreams.open("bench", client.instance, "", in, nil)
	if id != "1" {
		tb.Fatal(id)
	}
	var gate *streamGate
	if usesV2(c) {
		gate = newStreamGate()
		if err := gate.Activate(); err != nil {
			tb.Fatal(err)
		}
	}
	stream, ch, cleanup := host.streams.openGated(context.Background(), "bench", client.instance, nil, gate)
	tb.Cleanup(cleanup)
	if stream != "1" {
		tb.Fatal(stream)
	}
	src := bytes.Repeat([]byte{255}, 1024)
	return func(t testing.TB) {
		in <- handlers.ModelExecutionChunk{Payload: src}
		if _, err := callPlugin[rpcEmptyResponse](context.Background(), c, "usage.handle", pluginapi.UsageRecord{}); err != nil {
			t.Fatal(err)
		}
		if got := <-ch; !bytes.Equal(src, got.Payload) {
			t.Fatal("reverse stream lost bytes")
		}
	}
}
func TestV2SmallTransformBudget(t *testing.T) {
	k := wire.Key{Direction: wire.Plugin, ID: 28}
	src := pluginapi.RequestTransformRequest{Body: []byte("ok")}
	allocs := testing.AllocsPerRun(50, func() {
		if _, err := encodeV2(k, wire.Request, src); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 12 {
		t.Fatalf("%.0f allocations encoding small transform, want <= 12", allocs)
	}
}
func TestV2ReviewProbeFailure(t *testing.T) {
	for _, flag := range []string{"BAD_INIT", "SHORT_TABLE", "NO_CALL"} {
		t.Run(flag, func(t *testing.T) {
			d := t.TempDir()
			count := filepath.Join(d, "count")
			t.Setenv("CPA_INIT_COUNT", count)
			path := filepath.Join(d, "probe"+pluginExtension(runtime.GOOS))
			if out, e := exec.Command("cc", "-shared", "-fPIC", "-DINIT_COUNT", "-D"+flag, "testdata/v2_fixture/plugin.c", "-o", path).CombinedOutput(); e != nil {
				t.Fatal(e, string(out))
			}
			if c, e := (dynamicLibraryLoader{}).Open(pluginFile{ID: "probe", Path: path}, New()); e == nil {
				c.Shutdown()
				t.Fatal("unexpected success")
			}
			if b, e := os.ReadFile(count); e != nil || string(b) != "2" {
				t.Fatalf("initialization trace %q: %v", b, e)
			}
		})
	}
}
func TestV2ReviewForeignReply(t *testing.T) {
	c := fixtureClient(t, "FOREIGN_REPLY")
	if _, _, e := callPluginLifecycleRegistration(context.Background(), c, "plugin.register", rpcLifecycleRequest{SchemaVersion: 16}); e != nil {
		t.Fatal(e)
	}
}
