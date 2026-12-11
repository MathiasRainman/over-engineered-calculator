package game

import (
	"math/big"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// gameJS is the page's game, which shows the shop before the server answers.
const gameJS = "../web/static/game.js"

// block returns the text of game.js between start and the next end.
func block(test *testing.T, source, start, end string) string {
	test.Helper()
	_, after, ok := strings.Cut(source, start)
	if !ok {
		test.Fatalf("%s: no %q", gameJS, start)
	}
	body, _, ok := strings.Cut(after, end)
	if !ok {
		test.Fatalf("%s: %q does not end", gameJS, start)
	}
	return body
}

// sameNumber reports whether the JavaScript literal and the amount are the
// same number, compared exactly.
func sameNumber(test *testing.T, literal string, amount Amount) bool {
	test.Helper()
	want, ok := new(big.Rat).SetString(literal)
	if !ok {
		test.Fatalf("%s: %q is not a number", gameJS, literal)
	}
	got, ok := new(big.Rat).SetString(strconv.FormatFloat(amount.Mantissa, 'f', -1, 64) + "e" + strconv.Itoa(int(amount.Exponent)))
	return ok && got.Cmp(want) == 0
}

// The page's GENERATORS, UPGRADES and GEN_UPGRADE match Operators and
// Upgrades: ids, order, costs, rates, unlock rules and the upgrade of each.
func TestGameJSMatchesRules(test *testing.T) {
	raw, err := os.ReadFile(gameJS)
	if err != nil {
		test.Fatal(err)
	}
	source := string(raw)

	generator := regexp.MustCompile(`\{ id: "(\w+)", cost: ([\d.e]+), rate: ([\d.e]+) \}`)
	generators := generator.FindAllStringSubmatch(block(test, source, "var GENERATORS = [", "];"), -1)
	if len(generators) != len(Operators) {
		test.Fatalf("game.js has %d generators, rules.go %d operators", len(generators), len(Operators))
	}
	for idx, match := range generators {
		op := Operators[idx]
		if match[1] != op.ID || !sameNumber(test, match[2], op.Cost) || !sameNumber(test, match[3], op.Rate) {
			test.Errorf("generator %d: game.js %s cost %s rate %s, rules.go %+v", idx, match[1], match[2], match[3], op)
		}
	}

	pairing := regexp.MustCompile(`(\w+): "(\w+)"`)
	genUpgrade := map[string]string{}
	for _, match := range pairing.FindAllStringSubmatch(block(test, source, "var GEN_UPGRADE = {", "};"), -1) {
		genUpgrade[match[1]] = match[2]
	}
	upgraded := 0
	for _, op := range Operators {
		if genUpgrade[op.ID] != op.Upgrade {
			test.Errorf("upgrade of %s: game.js %q, rules.go %q", op.ID, genUpgrade[op.ID], op.Upgrade)
		}
		if op.Upgrade != "" {
			upgraded++
		}
	}
	if len(genUpgrade) != upgraded {
		test.Errorf("GEN_UPGRADE has %d entries: %v", len(genUpgrade), genUpgrade)
	}

	upgrade := regexp.MustCompile(`\{ id: "(\w+)", cost: ([\d.e]+), ready: function \(s\) \{ return s\.([\w.]+) >= (\d+); \} \}`)
	upgrades := upgrade.FindAllStringSubmatch(block(test, source, "var UPGRADES = [", "];"), -1)
	if len(upgrades) != len(Upgrades) {
		test.Fatalf("game.js has %d upgrades, rules.go %d", len(upgrades), len(Upgrades))
	}
	for idx, match := range upgrades {
		up := Upgrades[idx]
		if match[1] != up.ID || !sameNumber(test, match[2], up.Cost) {
			test.Errorf("upgrade %d: game.js %s cost %s, rules.go %s cost %+v", idx, match[1], match[2], up.ID, up.Cost)
		}
		parsed, err := strconv.ParseInt(match[4], 10, 32)
		if err != nil {
			test.Fatal(err)
		}
		threshold := int32(parsed)
		// at builds a player with only the counter game.js reads set to count.
		at := func(count int32) *Player {
			player := &Player{Owned: map[string]int32{}}
			switch field := match[3]; {
			case field == "presses":
				player.Presses = int64(count)
			case field == "calcs":
				player.Calculations = int64(count)
			case strings.HasPrefix(field, "owned."):
				player.Owned[strings.TrimPrefix(field, "owned.")] = count
			default:
				test.Fatalf("upgrade %s: game.js reads s.%s, unknown here", match[1], field)
			}
			return player
		}
		if up.ready(at(threshold-1)) || !up.ready(at(threshold)) {
			test.Errorf("upgrade %s: rules.go does not unlock at game.js's s.%s >= %d", up.ID, match[3], threshold)
		}
	}
}
