package registry

import (
	"reflect"
	"testing"
)

func TestLookupStaticModelInfoWithChannelQualifier(t *testing.T) {
	want := findStaticModel(getModels().CodexPro, "gpt-6-sol")
	if got := LookupStaticModelInfo("gpt-6-sol"); want == nil || !reflect.DeepEqual(got, want) {
		t.Errorf("global lookup of shared model gpt-6-sol = %+v, want Codex definition %+v", got, want)
	}
}
