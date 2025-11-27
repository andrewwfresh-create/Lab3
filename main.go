package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/joho/godotenv"
	tele "gopkg.in/telebot.v3"
)

// RateLimiter struct to handle user request limits
type RateLimiter struct {
	mu       sync.Mutex
	requests map[int64][]time.Time
	limit    int
	window   time.Duration
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		requests: make(map[int64][]time.Time),
		limit:    limit,
		window:   window,
	}
}

func (rl *RateLimiter) Allow(userID int64) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	userRequests, exists := rl.requests[userID]

	// Filter out old requests
	var validRequests []time.Time
	if exists {
		for _, t := range userRequests {
			if now.Sub(t) < rl.window {
				validRequests = append(validRequests, t)
			}
		}
	}

	if len(validRequests) >= rl.limit {
		rl.requests[userID] = validRequests // Update with cleaned up list
		return false
	}

	validRequests = append(validRequests, now)
	rl.requests[userID] = validRequests
	return true
}

// Giphy API response structures
type GiphyResponse struct {
	Data []struct {
		Images struct {
			Original struct {
				URL string `json:"url"`
			} `json:"original"`
		} `json:"images"`
	} `json:"data"`
}

type GiphyRandomResponse struct {
	Data struct {
		Images struct {
			Original struct {
				URL string `json:"url"`
			} `json:"original"`
		} `json:"images"`
	} `json:"data"`
}

func main() {
	// Load .env file
	if err := godotenv.Load(); err != nil {
		log.Println("Error loading .env file, relying on environment variables")
	}

	botToken := os.Getenv("TELEGRAM_BOT_TOKEN")
	giphyAPIKey := os.Getenv("GIPHY_API_KEY")

	if botToken == "" || giphyAPIKey == "" {
		log.Fatal("TELEGRAM_BOT_TOKEN and GIPHY_API_KEY must be set")
	}

	if strings.Contains(giphyAPIKey, "your_giphy_api_key") {
		log.Fatal("It looks like you haven't replaced the placeholder GIPHY_API_KEY in the .env file.")
	}

	pref := tele.Settings{
		Token:  botToken,
		Poller: &tele.LongPoller{Timeout: 10 * time.Second},
	}

	b, err := tele.NewBot(pref)
	if err != nil {
		log.Fatal(err)
		return
	}

	// Rate limiter: 3 requests per 1 minute
	limiter := NewRateLimiter(3, 1*time.Minute)

	// Keyboard
	menu := &tele.ReplyMarkup{ResizeKeyboard: true}
	btnCat := menu.Text("gif cat")
	btnDog := menu.Text("gif dog")
	btnFunny := menu.Text("gif funny")
	btnTennis := menu.Text("gif tennis")

	menu.Reply(
		menu.Row(btnCat, btnDog),
		menu.Row(btnFunny, btnTennis),
	)

	b.Handle("/start", func(c tele.Context) error {
		return c.Send("Hello! I can send you GIFs. Use /gif <keyword> or just /gif for a random one.\nYou can also use the keyboard below.", menu)
	})

	// Handle text messages that start with "gif" (for the keyboard buttons)
	b.Handle(tele.OnText, func(c tele.Context) error {
		text := c.Text()
		if strings.HasPrefix(strings.ToLower(text), "gif ") {
			return handleGifCommand(c, strings.TrimPrefix(text, "gif "), giphyAPIKey, limiter)
		}
		return nil
	})

	b.Handle("/gif", func(c tele.Context) error {
		query := c.Message().Payload
		return handleGifCommand(c, query, giphyAPIKey, limiter)
	})

	log.Println("Bot started!")
	b.Start()
}

func handleGifCommand(c tele.Context, query string, apiKey string, limiter *RateLimiter) error {
	userID := c.Sender().ID

	if !limiter.Allow(userID) {
		return c.Send("⚠️ Rate limit exceeded. You can only make 3 requests per minute.")
	}

	query = strings.TrimSpace(query)
	var gifURL string
	var err error

	if query == "" {
		gifURL, err = getRandomGif(apiKey)
	} else {
		gifURL, err = searchGif(apiKey, query)
	}

	if err != nil {
		log.Printf("Error fetching GIF: %v", err)
		return c.Send("Sorry, I couldn't find a GIF right now.")
	}

	if gifURL == "" {
		return c.Send("No GIFs found for that query.")
	}

	// Send the GIF as an animation (Telegram treats GIFs as animations usually, or documents)
	// Sending URL usually works and Telegram previews it, but sending as Animation is better.
	// However, telebot Send with URL might just send the text link if not wrapped.
	// Let's try sending as Animation/Video if possible, or just the URL which Telegram unfurls.
	// For best UX, let's send the URL directly but maybe as a Video or Animation object if we had the file.
	// Since we have a URL, sending it as a message is simplest, but let's try to make it look nice.
	// Telebot can send a file by URL.

	return c.Send(&tele.Animation{File: tele.FromURL(gifURL)})
}

func searchGif(apiKey, query string) (string, error) {
	baseURL := "https://api.giphy.com/v1/gifs/search"
	u, _ := url.Parse(baseURL)
	q := u.Query()
	q.Set("api_key", apiKey)
	q.Set("q", query)
	q.Set("limit", "1")
	q.Set("rating", "g")
	u.RawQuery = q.Encode()

	resp, err := http.Get(u.String())
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var result GiphyResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}

	if len(result.Data) > 0 {
		return result.Data[0].Images.Original.URL, nil
	}
	return "", nil
}

func getRandomGif(apiKey string) (string, error) {
	baseURL := "https://api.giphy.com/v1/gifs/random"
	u, _ := url.Parse(baseURL)
	q := u.Query()
	q.Set("api_key", apiKey)
	q.Set("rating", "g")
	u.RawQuery = q.Encode()

	resp, err := http.Get(u.String())
	if err != nil {
		return "", err
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var result GiphyRandomResponse
	if err := json.Unmarshal(body, &result); err != nil {
		log.Printf("Error decoding Giphy random response: %v\nBody: %s", err, string(body))
		// Try decoding as array just in case
		var arrayResult GiphyResponse
		if err2 := json.Unmarshal(body, &arrayResult); err2 == nil && len(arrayResult.Data) > 0 {
			return arrayResult.Data[0].Images.Original.URL, nil
		}
		return "", err
	}

	return result.Data.Images.Original.URL, nil
}
