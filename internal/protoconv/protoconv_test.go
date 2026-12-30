package protoconv

import (
	"reflect"
	"testing"
	"time"

	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/pkg/database"
)

func card(suit game.Suit, rank game.Rank) game.Card {
	return game.Card{Suit: suit, Rank: rank}
}

func TestCardFromProtoNilReturnsZero(t *testing.T) {
	if got := CardFromProto(nil); got.Valid() {
		t.Fatalf("CardFromProto(nil) = %v, 期望零值牌", got)
	}
}

func TestCardRoundTrip(t *testing.T) {
	cases := []game.Card{
		card(game.SuitLower, 1),
		card(game.SuitLower, 10),
		card(game.SuitUpper, 2),
		card(game.SuitUpper, 7),
	}
	for _, want := range cases {
		if got := CardFromProto(CardToProto(want)); got != want {
			t.Fatalf("round trip = %v, 期望 %v", got, want)
		}
	}
}

func TestCardsToProtoPreservesOrder(t *testing.T) {
	cards := []game.Card{card(game.SuitUpper, 3), card(game.SuitLower, 5), card(game.SuitUpper, 3)}
	out := CardsToProto(cards)
	if len(out) != len(cards) {
		t.Fatalf("len = %d, 期望 %d", len(out), len(cards))
	}
	for i, want := range cards {
		if got := CardFromProto(out[i]); got != want {
			t.Fatalf("out[%d] = %v, 期望 %v", i, got, want)
		}
	}
	if got := CardsToProto(nil); got == nil || len(got) != 0 {
		t.Fatalf("CardsToProto(nil) = %v, 期望空切片", got)
	}
}

func TestMeldToProto(t *testing.T) {
	meld := game.Meld{
		Kind:     game.MeldChi,
		FromSeat: 2,
		Cards:    []game.Card{card(game.SuitLower, 3), card(game.SuitLower, 4), card(game.SuitLower, 5)},
	}
	out := MeldToProto(meld)
	if int(out.GetKind()) != int(meld.Kind) {
		t.Fatalf("kind = %v, 期望 %v", out.GetKind(), meld.Kind)
	}
	if out.GetFromSeat() != 2 {
		t.Fatalf("from_seat = %d, 期望 2", out.GetFromSeat())
	}
	if len(out.GetCards()) != len(meld.Cards) {
		t.Fatalf("cards = %d 张, 期望 %d 张", len(out.GetCards()), len(meld.Cards))
	}
}

func TestRuleConfigRoundTrip(t *testing.T) {
	want := game.FullRuleConfig()
	got := RuleConfigFromProto(RuleConfigToProto(want))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, 期望 %+v", got, want)
	}
}

func TestXingwenInfinityGuiRuleRoundTrip(t *testing.T) {
	want := game.RuleConfig{
		Region: game.RegionXingwen, MaxPlayers: 4, BaseScore: 2, Cap: 80,
		BottomReveal: game.BottomRevealStart,
		SpecialPlays: []game.SpecialPlay{game.SpecialInfinityGui, game.SpecialRedBottom},
	}
	encoded := RuleConfigToProto(want)
	if got := encoded.SpecialPlays[0].String(); got != "SPECIAL_INFINITY_GUI" {
		t.Fatalf("无限归枚举描述符 = %q, 期望 SPECIAL_INFINITY_GUI", got)
	}
	if got := RuleConfigFromProto(encoded); !reflect.DeepEqual(got, want) {
		t.Fatalf("兴文无限归规则 round trip = %+v, 期望 %+v", got, want)
	}
}

func TestLuzhouWaterDriftRuleRoundTrip(t *testing.T) {
	want := game.DefaultRuleConfig()
	want.SpecialPlays = []game.SpecialPlay{game.SpecialWaterDrift, game.SpecialQRCode}
	encoded := RuleConfigToProto(want)
	if got := encoded.SpecialPlays[0].String(); got != "SPECIAL_WATER_DRIFT" {
		t.Fatalf("水上漂枚举描述符 = %q, 期望 SPECIAL_WATER_DRIFT", got)
	}
	if got := RuleConfigFromProto(encoded); !reflect.DeepEqual(got, want) {
		t.Fatalf("泸州水上漂规则 round trip = %+v, 期望 %+v", got, want)
	}
}

func TestRuleConfigFromProtoNilReturnsZero(t *testing.T) {
	if got := RuleConfigFromProto(nil); !reflect.DeepEqual(got, game.RuleConfig{}) {
		t.Fatalf("RuleConfigFromProto(nil) = %+v, 期望零值", got)
	}
}

func TestRecommendationToProto(t *testing.T) {
	if got := RecommendationToProto(nil); got != nil {
		t.Fatalf("RecommendationToProto(nil) = %v, 期望 nil", got)
	}

	rec := &game.Recommendation{
		Action:       "discard",
		Card:         card(game.SuitLower, 9),
		Cards:        []game.Card{card(game.SuitUpper, 1)},
		CompareCards: []game.Card{card(game.SuitLower, 2), card(game.SuitLower, 3), card(game.SuitLower, 4)},
		Reason:       "孤张",
		Score:        12,
	}
	out := RecommendationToProto(rec)
	if out.GetAction() != rec.Action || out.GetReason() != rec.Reason || int(out.GetScore()) != rec.Score {
		t.Fatalf("recommendation = %+v, 期望 action/reason/score 与输入一致", out)
	}
	if out.GetCard() == nil || CardFromProto(out.GetCard()) != rec.Card {
		t.Fatalf("card = %v, 期望 %v", out.GetCard(), rec.Card)
	}
	if len(out.GetCards()) != 1 || len(out.GetCompareCards()) != 3 {
		t.Fatalf("cards/compare = %d/%d, 期望 1/3", len(out.GetCards()), len(out.GetCompareCards()))
	}

	// 零值牌不合法时不应下发 card 字段，避免前端渲染出「一」以外的假牌。
	empty := RecommendationToProto(&game.Recommendation{Action: "pass"})
	if empty.GetCard() != nil {
		t.Fatalf("invalid card 被下发: %v", empty.GetCard())
	}
}

func TestClaimOptionsToProtoMapsChiCompare(t *testing.T) {
	if got := ClaimOptionsToProto(nil); got != nil {
		t.Fatalf("ClaimOptionsToProto(nil) = %v, 期望 nil", got)
	}

	opts := &game.ClaimOptions{
		CanHu: true, CanZhao: true, CanPeng: true, CanChi: true, MustClaim: true,
		ChiOptions: [][2]game.Card{
			{card(game.SuitLower, 4), card(game.SuitLower, 5)},
			{card(game.SuitUpper, 2), card(game.SuitUpper, 3)},
		},
		ChiCompareOptions: [][][3]game.Card{
			{
				{card(game.SuitLower, 6), card(game.SuitLower, 7), card(game.SuitLower, 8)},
			},
			// 第二种吃法无比牌候选，长度可短于 ChiOptions。
		},
	}
	out := ClaimOptionsToProto(opts)
	if !out.GetCanHu() || !out.GetCanZhao() || !out.GetCanPeng() || !out.GetCanChi() || !out.GetMustClaim() {
		t.Fatalf("flags = %+v, 期望全部为 true", out)
	}
	if len(out.GetChiOptions()) != 2 {
		t.Fatalf("chi_options = %d, 期望 2", len(out.GetChiOptions()))
	}
	first := out.GetChiOptions()[0]
	if CardFromProto(first.GetFirst()) != opts.ChiOptions[0][0] || CardFromProto(first.GetSecond()) != opts.ChiOptions[0][1] {
		t.Fatalf("first chi pair = %v/%v, 期望 %v/%v",
			first.GetFirst(), first.GetSecond(), opts.ChiOptions[0][0], opts.ChiOptions[0][1])
	}
	if len(first.GetCompareOptions()) != 1 || len(first.GetCompareOptions()[0].GetCards()) != 3 {
		t.Fatalf("first compare = %+v, 期望 1 组 3 张", first.GetCompareOptions())
	}
	if len(out.GetChiOptions()[1].GetCompareOptions()) != 0 {
		t.Fatalf("second compare = %+v, 期望为空", out.GetChiOptions()[1].GetCompareOptions())
	}
}

func TestRoundSummaryToProto(t *testing.T) {
	finished := time.Unix(1700000000, 0)
	summary := database.RoundSummary{
		RoundID: "r1", RoomID: "123456", CompetitionID: "654321", GameMode: "三人",
		RoundNo: 2, RoundsTotal: 8, Reason: "hu", WinnerSeat: 1,
		MySeat: 0, MyDelta: -12, MyMatchTot: 30, FinalRound: true, FinishedAt: finished,
	}
	out := RoundSummaryToProto(summary)
	if out.GetRoundId() != "r1" || out.GetRoomId() != "123456" || out.GetCompetitionId() != "654321" {
		t.Fatalf("ids = %+v, 与输入不一致", out)
	}
	if out.GetRound() != 2 || out.GetRounds() != 8 || out.GetWinnerSeat() != 1 || out.GetMySeat() != 0 {
		t.Fatalf("seats/rounds = %+v, 与输入不一致", out)
	}
	if out.GetMyDelta() != -12 || out.GetMyMatchTotal() != 30 || !out.GetFinalRound() {
		t.Fatalf("totals = %+v, 与输入不一致", out)
	}
	if out.GetFinishedAt() != finished.Unix() {
		t.Fatalf("finished_at = %d, 期望 %d", out.GetFinishedAt(), finished.Unix())
	}
}

func TestCardsJSONRoundTrip(t *testing.T) {
	cards := []game.Card{card(game.SuitLower, 1), card(game.SuitUpper, 10)}
	raw := CardsJSON(cards)
	if want := `[{"suit":1,"rank":1},{"suit":2,"rank":10}]`; raw != want {
		t.Fatalf("CardsJSON = %s, 期望 %s", raw, want)
	}
	out := DecodeHistoryCards(raw)
	if len(out) != 2 || CardFromProto(out[0]) != cards[0] || CardFromProto(out[1]) != cards[1] {
		t.Fatalf("DecodeHistoryCards = %+v, 期望与输入一致", out)
	}
	if got := CardsJSON(nil); got != "[]" {
		t.Fatalf("CardsJSON(nil) = %s, 期望 []", got)
	}
	if got := DecodeHistoryCards("not json"); got != nil {
		t.Fatalf("DecodeHistoryCards(非法内容) = %v, 期望 nil", got)
	}
}

func TestCompetitionToProto(t *testing.T) {
	created := time.Unix(1700000000, 0)
	summary := database.CompetitionSummary{
		Competition:  database.Competition{CompetitionID: "123456", OwnerID: "u1", CreatedAt: created},
		MyRole:       "owner",
		MemberCount:  5,
		PendingCount: 2,
	}
	out := CompetitionSummaryToProto(summary)
	if out.GetCompetitionId() != "123456" || out.GetOwnerId() != "u1" || out.GetMyRole() != "owner" {
		t.Fatalf("summary = %+v, 与输入不一致", out)
	}
	if out.GetMemberCount() != 5 || out.GetPendingCount() != 2 || out.GetCreatedAt() != created.Unix() {
		t.Fatalf("counts/time = %+v, 与输入不一致", out)
	}

	joined := created.Add(time.Hour)
	members := []database.CompetitionMember{
		{UserID: "u1", Nickname: "甲", Status: "active", JoinedAt: &joined},
		{UserID: "u2", Nickname: "乙", Status: "pending"},
	}
	outMembers := CompetitionMembersToProto(members)
	if len(outMembers) != 2 {
		t.Fatalf("members = %d, 期望 2", len(outMembers))
	}
	if outMembers[0].GetJoinedAt() != joined.Unix() {
		t.Fatalf("joined_at = %d, 期望 %d", outMembers[0].GetJoinedAt(), joined.Unix())
	}
	if outMembers[1].GetJoinedAt() != 0 {
		t.Fatalf("未加入成员 joined_at = %d, 期望 0", outMembers[1].GetJoinedAt())
	}
	if got := CompetitionMembersToProto(nil); got == nil || len(got) != 0 {
		t.Fatalf("CompetitionMembersToProto(nil) = %v, 期望空切片", got)
	}
}
