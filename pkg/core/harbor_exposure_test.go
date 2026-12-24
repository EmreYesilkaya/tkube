package core

import (
	"reflect"
	"testing"
)

func TestHarborExposure(t *testing.T) {
	internal := harborExposure(0)
	if _, ok := internal["nodePort"]; ok || internal["type"] != "clusterIP" {
		t.Fatal(internal)
	}
	public := harborExposure(31025)
	want := map[string]any{"ports": map[string]any{"http": map[string]any{"nodePort": 31025}}}
	if public["type"] != "nodePort" || !reflect.DeepEqual(public["nodePort"], want) {
		t.Fatal(public)
	}
}
