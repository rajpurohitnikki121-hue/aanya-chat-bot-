package games

import (
	"bufio"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Word sources, same ones most Wordle-clone bots use. Downloaded once and
// cached to disk; if the download fails (no network, host unreachable) we
// fall back to the small built-in lists below so the game still works.
const (
	sourceSGBWords   = "https://raw.githubusercontent.com/charlesreid1/five-letter-words/master/sgb-words.txt" // 5-letter answers
	sourceGoogle10k  = "https://raw.githubusercontent.com/first20hours/google-10000-english/master/google-10000-english.txt"
	sourceWordsAlpha = "https://raw.githubusercontent.com/dwyl/english-words/master/words_alpha.txt" // full dictionary, for valid-guess checks
	wordlistCacheDir = "data/wordlists"
)

var (
	wordlistMu     sync.Mutex
	answersFor     = map[int][]string{}        // wordLength -> answer pool
	validFor       = map[int]map[string]bool{} // wordLength -> set of guessable words
	wordlistsReady bool
)

// Small built-in fallback so the game works even with zero network access.
var fallbackAnswers = map[int][]string{
	4: {"GOLD", "FIRE", "BLUE", "ROSE", "MOON", "STAR", "RAIN", "SNOW", "LEAF", "WIND", "PLAY", "GAME", "BOOK", "TREE", "FISH"},
	5: {"APPLE", "HOUSE", "MUSIC", "DANCE", "SMILE", "LIGHT", "WATER", "HEART", "DREAM", "CLOUD", "BRAVE", "PLANT", "TRAIN", "QUIET", "SWEET"},
	6: {"FLOWER", "GARDEN", "WINTER", "SPRING", "SUMMER", "SILVER", "GOLDEN", "BRIGHT", "GENTLE", "ORANGE", "PURPLE", "YELLOW", "LISTEN", "FRIEND", "ISLAND"},
}

// EnsureWordLists tries to download real word lists for the given lengths in
// the background; until/unless that succeeds, RandomAnswer and IsValidGuess
// work fine off the built-in fallback lists, so callers never need to block
// on this.
func EnsureWordLists(lengths []int) {
	go func() {
		if err := loadWordLists(lengths); err != nil {
			// Not fatal — fallback lists already cover every length.
			return
		}
		wordlistMu.Lock()
		wordlistsReady = true
		wordlistMu.Unlock()
	}()
}

func loadWordLists(lengths []int) error {
	if err := os.MkdirAll(wordlistCacheDir, 0755); err != nil {
		return err
	}

	fiveLetter, err := fetchCachedLines("sgb-words.txt", sourceSGBWords)
	if err != nil {
		return err
	}
	google10k, err := fetchCachedLines("google-10000-english.txt", sourceGoogle10k)
	if err != nil {
		return err
	}
	dictionary, err := fetchCachedLines("words_alpha.txt", sourceWordsAlpha)
	if err != nil {
		return err
	}

	byLen := map[int][]string{}
	for _, w := range google10k {
		byLen[len(w)] = append(byLen[len(w)], w)
	}

	validByLen := map[int]map[string]bool{}
	for _, w := range dictionary {
		l := len(w)
		if l < 4 || l > 6 {
			continue
		}
		if validByLen[l] == nil {
			validByLen[l] = map[string]bool{}
		}
		validByLen[l][w] = true
	}

	wordlistMu.Lock()
	defer wordlistMu.Unlock()
	for _, l := range lengths {
		switch l {
		case 5:
			if len(fiveLetter) > 0 {
				answersFor[5] = fiveLetter
			}
		default:
			if len(byLen[l]) > 0 {
				answersFor[l] = byLen[l]
			}
		}
		if validByLen[l] != nil {
			validFor[l] = validByLen[l]
		}
	}
	return nil
}

// fetchCachedLines reads a word list from the on-disk cache, downloading it
// first if it isn't cached yet. Lines are upper-cased, alpha-only, trimmed.
func fetchCachedLines(cacheName, url string) ([]string, error) {
	cachePath := filepath.Join(wordlistCacheDir, cacheName)

	if data, err := os.ReadFile(cachePath); err == nil {
		return parseWordLines(string(data)), nil
	}

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	_ = os.WriteFile(cachePath, body, 0644)
	return parseWordLines(string(body)), nil
}

func parseWordLines(raw string) []string {
	var out []string
	scanner := bufio.NewScanner(strings.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		w := strings.ToUpper(strings.TrimSpace(scanner.Text()))
		if w == "" {
			continue
		}
		isAlpha := true
		for _, r := range w {
			if r < 'A' || r > 'Z' {
				isAlpha = false
				break
			}
		}
		if isAlpha {
			out = append(out, w)
		}
	}
	return out
}

// RandomAnswer picks a random answer word of the given length.
func RandomAnswer(length int) string {
	wordlistMu.Lock()
	pool := answersFor[length]
	wordlistMu.Unlock()

	if len(pool) == 0 {
		pool = fallbackAnswers[length]
	}
	if len(pool) == 0 {
		pool = fallbackAnswers[5]
	}
	return pool[rand.Intn(len(pool))]
}

// IsValidGuess reports whether word is an acceptable guess for the given
// length. If no real dictionary is loaded yet, any alphabetic word of the
// right length is accepted (same fallback behavior the original spec calls
// for when word lists can't be fetched).
func IsValidGuess(word string, length int) bool {
	word = strings.ToUpper(strings.TrimSpace(word))
	if len(word) != length {
		return false
	}
	for _, r := range word {
		if r < 'A' || r > 'Z' {
			return false
		}
	}

	wordlistMu.Lock()
	set := validFor[length]
	wordlistMu.Unlock()

	if set == nil {
		return true // no dictionary loaded yet — accept any alphabetic word
	}
	return set[word]
}
