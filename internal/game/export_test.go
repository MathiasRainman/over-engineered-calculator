package game

// Price is the price of the next operator id for a player who owns owned
// of them, for tests in package game_test that use the real module.
func Price(ar Arithmetic, id string, owned int32) (Amount, error) {
	op, _, _ := operator(id)
	engine := &calc{ar: ar}
	amount := engine.price(&Player{Owned: map[string]int32{id: owned}}, op)
	return amount, engine.err
}
