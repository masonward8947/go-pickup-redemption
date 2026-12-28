package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pickupdemo/internal/common"
)

type State struct {
	Orders map[string]common.Order `json:"orders"`
}

type Service struct {
	mu     sync.Mutex
	path   string
	state  State
	pickup string
	client *http.Client
	alt    *altStore
}

type apiError struct {
	status int
	code   string
}

func (e *apiError) Error() string       { return e.code }
func bad(status int, code string) error { return &apiError{status, code} }

func respondError(w http.ResponseWriter, err error) {
	var e *apiError
	if errors.As(err, &e) {
		common.Fail(w, e.status, e.code)
		return
	}
	log.Print(err)
	common.Fail(w, 500, "internal_error")
}

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func openService(path, pickup string, seed common.Seed) (*Service, error) {
	s := &Service{path: path, pickup: strings.TrimRight(pickup, "/"), client: &http.Client{Timeout: 3 * time.Second}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		s.state = State{Orders: map[string]common.Order{}}
		for _, o := range seed.Orders {
			s.state.Orders[o.ID] = o
		}
		if err := common.Save(path, s.state); err != nil {
			return nil, err
		}
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.state); err != nil {
		return nil, err
	}
	if s.state.Orders == nil {
		return nil, errors.New("invalid state: missing orders")
	}
	return s, nil
}

// Caller holds s.mu. Memory changes only after the new state is saved.
func (s *Service) commit(next State) error {
	if err := common.Save(s.path, next); err != nil {
		return err
	}
	s.state = next
	return nil
}

func (s *Service) fetchPickup(path string, out any) error {
	resp, err := s.client.Get(s.pickup + path)
	if err != nil {
		return bad(503, "pickup_unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return bad(404, "pickup_point_not_found")
	}
	if resp.StatusCode != 200 {
		return bad(503, "pickup_unavailable")
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
		return bad(503, "pickup_unavailable")
	}
	return nil
}

func (s *Service) point(id string) (common.Point, error) {
	var p common.Point
	if id == "" {
		return p, bad(404, "pickup_point_not_found")
	}
	err := s.fetchPickup("/pickup-points/"+url.PathEscape(id), &p)
	return p, err
}

func (s *Service) create(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PickupPointID string `json:"pickup_point_id"`
		Item          string `json:"item"`
		Quantity      int    `json:"quantity"`
	}
	if err := common.Decode(w, r, &in); err != nil || strings.TrimSpace(in.PickupPointID) == "" ||
		strings.TrimSpace(in.Item) == "" || in.Quantity < 1 || in.Quantity > 1000 {
		common.Fail(w, 400, "invalid_request")
		return
	}
	if _, err := s.point(in.PickupPointID); err != nil {
		respondError(w, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := randomID(12)
	for {
		if _, exists := s.state.Orders[id]; !exists {
			break
		}
		id = randomID(12)
	}
	o := common.Order{ID: id, PickupPointID: in.PickupPointID, Item: in.Item, Quantity: in.Quantity, Status: "pending"}
	next := common.Clone(s.state)
	next.Orders[id] = o
	if err := s.commit(next); err != nil {
		respondError(w, err)
		return
	}
	common.Write(w, 201, o)
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.state.Orders[r.PathValue("id")]
	if ok && s.alt != nil && s.alt.redeemed[o.ID] {
		o.Status = "redeemed"
	}
	if !ok {
		common.Fail(w, 404, "order_not_found")
		return
	}
	common.Write(w, 200, o)
}

func (s *Service) arrive(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.PathValue("id")
	o, ok := s.state.Orders[id]
	if !ok {
		common.Fail(w, 404, "order_not_found")
		return
	}
	if s.alt != nil && s.alt.redeemed[id] {
		o.Status = "redeemed"
	}
	if o.Status == "redeemed" {
		common.Fail(w, 409, "already_redeemed")
		return
	}
	if o.Status == "pending" {
		if _, err := s.point(o.PickupPointID); err != nil {
			respondError(w, err)
			return
		}
		o.Status = "arrived"
		next := common.Clone(s.state)
		next.Orders[id] = o
		if err := s.commit(next); err != nil {
			respondError(w, err)
			return
		}
	}
	common.Write(w, 200, o)
}

func (s *Service) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		var h map[string]string
		if err := s.fetchPickup("/health", &h); err != nil {
			common.Fail(w, 503, "pickup_unavailable")
			return
		}
		common.Write(w, 200, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /pickup-points", func(w http.ResponseWriter, r *http.Request) {
		var out map[string][]common.Point
		if err := s.fetchPickup("/pickup-points", &out); err != nil {
			respondError(w, err)
			return
		}
		common.Write(w, 200, out)
	})
	mux.HandleFunc("GET /pickup-points/{id}", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.point(r.PathValue("id"))
		if err != nil {
			respondError(w, err)
			return
		}
		common.Write(w, 200, p)
	})
	mux.HandleFunc("POST /orders", s.create)
	mux.HandleFunc("GET /orders/{id}", s.get)
	mux.HandleFunc("POST /orders/{id}/arrive", s.arrive)
	s.registerExtra(mux)
	return mux
}

func main() {
	seed, err := common.LoadSeed()
	if err != nil {
		log.Fatal(err)
	}
	dir := common.Env("DATA_DIR", "./runtime-data")
	s, err := openService(filepath.Join(dir, "state.json"), "http://127.0.0.1:"+common.Env("PICKUP_PORT", "8081"), seed)
	if err != nil {
		log.Fatal(fmt.Errorf("open state: %w", err))
	}
	s.alt, err = loadAlt(filepath.Join(dir, "redemptions.journal"))
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.ListenAndServe("127.0.0.1:"+common.Env("PORT", "8080"), s.handler()))
}
