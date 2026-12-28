package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"pickupdemo/internal/common"
)

func TestConcurrentRedemptionPersists(t *testing.T) {
	pickup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		common.Write(w, 200, common.Point{ID: "P1"})
	}))
	defer pickup.Close()
	path := filepath.Join(t.TempDir(), "state.json")
	seed := common.Seed{Orders: []common.Order{{ID: "o1", PickupPointID: "P1", Item: "test", Quantity: 1, Status: "arrived"}}}
	s, err := openService(path, pickup.URL, seed)
	if err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	w := call("POST", "/orders/o1/redemption-code", "")
	if w.Code != 201 {
		t.Fatalf("generate: %d %s", w.Code, w.Body)
	}
	var c map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan int, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- call("POST", "/redemptions", `{"code":"`+c["code"]+`","pickup_point_id":"P1"}`).Code
		}()
	}
	wg.Wait()
	close(results)
	counts := map[int]int{}
	for c := range results {
		counts[c]++
	}
	if counts[201] != 1 || counts[409] != 11 {
		t.Fatalf("unexpected results: %v", counts)
	}
	restored, err := openService(path, pickup.URL, seed)
	if err != nil {
		t.Fatal(err)
	}
	if restored.state.Orders["o1"].Status != "redeemed" || len(restored.state.Redemptions) != 1 {
		t.Fatalf("state not persisted: %+v", restored.state)
	}
}
