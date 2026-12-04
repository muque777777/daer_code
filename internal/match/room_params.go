package match

import (
	"github.com/muque777777/daer_code/internal/game"
)

func paramString(params map[string]interface{}, key string) string {
	if value, ok := params[key].(string); ok {
		return value
	}
	return ""
}

func paramInt(params map[string]interface{}, key string) int {
	switch value := params[key].(type) {
	case int:
		return value
	case int64:
		return int(value)
	case float64:
		return int(value)
	default:
		return 0
	}
}

func paramBool(params map[string]interface{}, key string) bool {
	if value, ok := params[key].(bool); ok {
		return value
	}
	return false
}

func paramSpecialPlays(params map[string]interface{}, key string) []game.SpecialPlay {
	var result []game.SpecialPlay
	switch values := params[key].(type) {
	case []int:
		for _, value := range values {
			result = append(result, game.SpecialPlay(value))
		}
	case []interface{}:
		for _, value := range values {
			switch number := value.(type) {
			case float64:
				result = append(result, game.SpecialPlay(int(number)))
			case int:
				result = append(result, game.SpecialPlay(number))
			}
		}
	}
	return result
}

func specialPlaysToInts(plays []game.SpecialPlay) []int {
	result := make([]int, 0, len(plays))
	for _, play := range plays {
		result = append(result, int(play))
	}
	return result
}
