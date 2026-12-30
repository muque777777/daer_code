package rpc

import (
	"encoding/json"
	"testing"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/pkg/database"
)

func TestHistoryDealFromRecord(t *testing.T) {
	base, ok := game.DemoDeck("tianhu", 0)
	if !ok {
		t.Fatal("preset not built")
	}
	for dealer := 0; dealer < 3; dealer++ {
		actual := game.RotateDeck(base, dealer)
		relative := game.RelativeDeck(actual, dealer)
		raw, err := json.Marshal(relative)
		if err != nil {
			t.Fatalf("marshal deck: %v", err)
		}
		deal := historyDealFromRecord(database.RoundDeal{
			RoundID: "r-1", DealerSeat: dealer, Cards: raw, DeckHash: game.DeckHash(relative),
		})
		if !deal.GetAvailable() {
			t.Fatalf("dealer %d: deal unavailable", dealer)
		}
		if len(deal.GetHands()) != 3 {
			t.Fatalf("dealer %d: hands = %d", dealer, len(deal.GetHands()))
		}
		for seat, hand := range deal.GetHands() {
			if int(hand.GetSeat()) != seat {
				t.Fatalf("dealer %d: hand %d seat = %d", dealer, seat, hand.GetSeat())
			}
			cards := hand.GetCards()
			if len(cards) != 20 {
				t.Fatalf("dealer %d seat %d: %d cards", dealer, seat, len(cards))
			}
			for i, card := range cards {
				want := actual[seat*20+i]
				if card.GetSuit() != daerapi.Suit(want.Suit) || card.GetRank() != int32(want.Rank) || card.GetQr() != want.QR {
					t.Fatalf("dealer %d seat %d card %d = %v, want %v", dealer, seat, i, card, want)
				}
			}
		}
		wall := deal.GetWall()
		if len(wall) != 20 {
			t.Fatalf("dealer %d: wall = %d cards", dealer, len(wall))
		}
		for i, card := range wall {
			want := actual[60+i]
			if card.GetSuit() != daerapi.Suit(want.Suit) || card.GetRank() != int32(want.Rank) || card.GetQr() != want.QR {
				t.Fatalf("dealer %d wall card %d = %v, want %v", dealer, i, card, want)
			}
		}
		if deal.GetDeckHash() != game.DeckHash(relative) {
			t.Fatalf("dealer %d: deck hash = %q", dealer, deal.GetDeckHash())
		}
	}
}

func TestHistoryDealFromRecordRejectsBroken(t *testing.T) {
	broken := historyDealFromRecord(database.RoundDeal{Cards: json.RawMessage(`not-json`)})
	if broken == nil || broken.GetAvailable() {
		t.Fatalf("broken record = %v, want available=false", broken)
	}
	short, _ := json.Marshal(game.NewDeck()[:60])
	invalid := historyDealFromRecord(database.RoundDeal{Cards: short, DealerSeat: 0})
	if invalid == nil || invalid.GetAvailable() {
		t.Fatalf("short deck = %v, want available=false", invalid)
	}
	badDealer := historyDealFromRecord(database.RoundDeal{Cards: short, DealerSeat: 3})
	if badDealer == nil || badDealer.GetAvailable() {
		t.Fatalf("bad dealer = %v, want available=false", badDealer)
	}
}
