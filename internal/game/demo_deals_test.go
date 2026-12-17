package game

import "testing"

func TestDemoPresetsValid(t *testing.T) {
	for _, name := range DemoPresets {
		deck, ok := DemoDeck(name, 0)
		if !ok {
			t.Fatalf("preset %s: not built", name)
		}
		if err := ValidateDeck(deck); err != nil {
			t.Fatalf("preset %s: %v", name, err)
		}
		if DeckHash(deck) == "" {
			t.Fatalf("preset %s: empty hash", name)
		}
	}
}

func TestRotateDeckKeepsWall(t *testing.T) {
	deck, ok := DemoDeck("tianhu", 0)
	if !ok {
		t.Fatal("preset not built")
	}
	rotated := RotateDeck(deck, 2)
	for i := 0; i < 3; i++ {
		src := i * 20
		dst := ((2 + i) % 3) * 20
		for j := 0; j < 20; j++ {
			if rotated[dst+j] != deck[src+j] {
				t.Fatalf("seat block %d not rotated", i)
			}
		}
	}
	for i := 60; i < 80; i++ {
		if rotated[i] != deck[i] {
			t.Fatalf("wall card %d changed", i)
		}
	}
}

func TestRelativeDeckRoundTrip(t *testing.T) {
	deck, ok := DemoDeck("kun", 0)
	if !ok {
		t.Fatal("preset not built")
	}
	for dealer := 0; dealer < 3; dealer++ {
		actual := RotateDeck(deck, dealer)
		relative := RelativeDeck(actual, dealer)
		for i := range deck {
			if relative[i].Face() != deck[i].Face() {
				t.Fatalf("dealer %d: card %d = %v, want %v", dealer, i, relative[i].Face(), deck[i].Face())
			}
		}
	}
}

func TestEngineUsesInjectedDeck(t *testing.T) {
	deck, ok := DemoDeck("qr", 1)
	if !ok {
		t.Fatal("preset not built")
	}
	engine := NewEngine([]string{"a", "b", "c"}, DefaultRuleConfig(), 1, 1)
	if err := engine.SetDeck(deck); err != nil {
		t.Fatalf("set deck: %v", err)
	}
	if err := engine.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	initial := engine.InitialDeck()
	if len(initial) != TotalCards {
		t.Fatalf("initial deck = %d cards", len(initial))
	}
	// 预设中的小一二维码保留，同时补齐大拾二维码。
	lowerQR, upperQR := 0, 0
	for _, card := range initial {
		if !card.QR {
			continue
		}
		if card.Suit == SuitLower && card.Rank == 1 {
			lowerQR++
		}
		if card.Suit == SuitUpper && card.Rank == 10 {
			upperQR++
		}
	}
	if lowerQR != 1 || upperQR != 1 {
		t.Fatalf("qr cards lower=%d upper=%d, want 1 each", lowerQR, upperQR)
	}
}

func TestValidateDeckRejectsOverflow(t *testing.T) {
	deck := NewDeck()
	deck[0] = deck[4] // 让同一牌面出现 5 张
	if err := ValidateDeck(deck); err == nil {
		t.Fatal("expected overflow error")
	}
}
