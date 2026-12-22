package cookbook

import (
	"errors"
	"strings"
	"testing"
)

func TestSplicePoolKeepsEveryOtherByteAndTheShapeOfTheEntry(t *testing.T) {
	const in = "{\n" +
		"\t\"one\": [\"a\", \"b\"],\n" +
		"\t\"two\": {\n\t\t\"members\": [\n\t\t\t\"a\"\n\t\t],\n\t\t\"unknown\": \"drop\"\n\t},\n" +
		"\t\"th\\\"ree\":   [ \"c\" ]\n" +
		"}"
	one := Pool{Members: []PoolMember{{Alias: "b"}, {Alias: "a"}}, Strategies: []string{"step"}}
	two := Pool{Members: []PoolMember{{Alias: "a"}, {Plan: "max", Model: "m", Surplus: true}}, Reserve: true}
	tri := Pool{Members: []PoolMember{{Alias: "z"}}}
	for _, tc := range []struct {
		name string
		pool Pool
		want string
	}{
		{"one", one, strings.Replace(in, `["a", "b"]`, `{"members": ["b", "a"], "strategies": ["step"]}`, 1)},
		{"two", two, strings.Replace(in, "{\n\t\t\"members\": [\n\t\t\t\"a\"\n\t\t],\n\t\t\"unknown\": \"drop\"\n\t}",
			"{\n\t\t\"members\": [\n\t\t\t\"a\",\n\t\t\t{\n\t\t\t\t\"plan\": \"max\",\n\t\t\t\t\"model\": \"m\",\n\t\t\t\t\"surplus\": true\n\t\t\t}\n\t\t],\n\t\t\"reserve\": true\n\t}", 1)},
		{`th"ree`, tri, strings.Replace(in, `[ "c" ]`, `["z"]`, 1)},
	} {
		got, err := SplicePool([]byte(in), tc.name, tc.pool)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if string(got) != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
		if _, err := ParsePools(got); err != nil {
			t.Errorf("%s: the result does not parse: %v", tc.name, err)
		}
	}
}

func TestPoolBaseChangesOnlyWithItsOwnEntry(t *testing.T) {
	const in = `{"one": ["a"], "two": ["b"]}` + "\n"
	before, err := PoolBase([]byte(in), "one")
	if err != nil || !strings.HasPrefix(before, "sha256:") || len(before) != len("sha256:")+64 {
		t.Fatalf("PoolBase = %q, %v", before, err)
	}
	other, err := SplicePool([]byte(in), "two", Pool{Members: []PoolMember{{Alias: "z"}}})
	if err != nil {
		t.Fatal(err)
	}
	if now, _ := PoolBase(other, "one"); now != before {
		t.Errorf("an edit of another Pool changed the base: %s -> %s", before, now)
	}
	own, _ := SplicePool([]byte(in), "one", Pool{Members: []PoolMember{{Alias: "z"}}})
	if now, _ := PoolBase(own, "one"); now == before {
		t.Error("an edit of the Pool kept its base")
	}
}

func TestSplicePoolRefusesAPoolTheFileLacks(t *testing.T) {
	if _, err := SplicePool([]byte(`{"one": ["a"]}`), "nope", Pool{}); !errors.Is(err, ErrNoPool) {
		t.Errorf("SplicePool = %v, want ErrNoPool", err)
	}
	if _, err := PoolBase([]byte(`["a"]`), "one"); err == nil {
		t.Error("a file that is not an object has a Pool")
	}
}
