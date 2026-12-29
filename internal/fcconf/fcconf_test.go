package fcconf

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestTheConfigIsTheOneThatWasTried(t *testing.T) {
	golden, err := os.ReadFile("testdata/config.json")
	if err != nil {
		t.Fatal(err)
	}
	data, err := Config(4, 2048, 15)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%s\nwant\n%s", data, golden)
	}
}

func TestEachVMGetsItsOwnNumbers(t *testing.T) {
	data, err := Config(1, 512, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"vcpu_count": 1,`, `"mem_size_mib": 512`, ` brig.idle=0"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("%s is not in\n%s", want, data)
		}
	}
}
