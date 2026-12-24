package wire

import "testing"

func TestCheckCommands(t *testing.T) {
	arg := func(names ...string) []ArgSpec {
		var list []ArgSpec
		for _, n := range names {
			list = append(list, ArgSpec{Name: n, Options: []string{"a", "b"}})
		}
		return list
	}
	for name, c := range map[string]struct {
		list []CmdSpec
		ok   bool
	}{
		"different":       {[]CmdSpec{{Name: "x", Args: arg("a", "b")}, {Name: "y", Args: arg("a", "b")}}, true},
		"name twice":      {[]CmdSpec{{Name: "x"}, {Name: "x"}}, false},
		"argument twice":  {[]CmdSpec{{Name: "x", Args: arg("a", "a")}}, false},
		"but for a space": {[]CmdSpec{{Name: "x"}, {Name: "x "}}, false},
		"option twice":    {[]CmdSpec{{Name: "x", Args: []ArgSpec{{Name: "a", Options: []string{"o", "o"}}}}}, false},
		"far too many":    {make([]CmdSpec, 33), false},
		"nothing to give": {nil, true},
	} {
		if err := CheckCommands(&c.list); (err == nil) != c.ok || c.list == nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
