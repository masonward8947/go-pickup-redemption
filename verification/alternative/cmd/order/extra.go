package main

import (
	"bufio"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"pickupdemo/internal/common"
)

// Alternative implementation: an append-only journal stores redemption events.
// Order status is derived from that journal when orders are read.
type altEvent struct {
	Kind          string `json:"kind"`
	OrderID       string `json:"order_id"`
	PickupPointID string `json:"pickup_point_id,omitempty"`
	Code          string `json:"code"`
	RedeemedAt    string `json:"redeemed_at,omitempty"`
}

type altRecord struct {
	OrderID       string `json:"order_id"`
	PickupPointID string `json:"pickup_point_id"`
	Code          string `json:"code"`
	RedeemedAt    string `json:"redeemed_at"`
}

type altStore struct {
	path     string
	byOrder  map[string]string
	byCode   map[string]string
	redeemed map[string]bool
	records  []altRecord
}

func (a *altStore) apply(e altEvent) {
	if e.Kind == "code" {
		a.byOrder[e.OrderID] = e.Code
		a.byCode[e.Code] = e.OrderID
	} else if e.Kind == "redeem" {
		a.redeemed[e.OrderID] = true
		a.records = append(a.records, altRecord{e.OrderID, e.PickupPointID, e.Code, e.RedeemedAt})
	}
}

func loadAlt(path string) (*altStore, error) {
	a := &altStore{path: path, byOrder: map[string]string{}, byCode: map[string]string{}, redeemed: map[string]bool{}}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e altEvent
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, err
		}
		a.apply(e)
	}
	return a, sc.Err()
}

func (a *altStore) append(e altEvent) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	cerr := f.Close()
	if err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	a.apply(e)
	return nil
}

func (s *Service) registerExtra(mux *http.ServeMux) {
	mux.HandleFunc("POST /orders/{id}/redemption-code", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		id := r.PathValue("id")
		o, exists := s.state.Orders[id]
		if !exists {
			common.Fail(w, 404, "order_not_found")
			return
		}
		if s.alt.redeemed[id] {
			common.Fail(w, 409, "already_redeemed")
			return
		}
		if o.Status != "arrived" {
			common.Fail(w, 409, "order_not_arrived")
			return
		}
		if _, err := s.point(o.PickupPointID); err != nil {
			respondError(w, err)
			return
		}
		code, exists := s.alt.byOrder[id]
		status := http.StatusOK
		if !exists {
			for {
				b := make([]byte, 10)
				if _, err := rand.Read(b); err != nil {
					respondError(w, err)
					return
				}
				code = "pk-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
				if _, used := s.alt.byCode[code]; !used {
					break
				}
			}
			if err := s.alt.append(altEvent{Kind: "code", OrderID: id, Code: code}); err != nil {
				respondError(w, err)
				return
			}
			status = http.StatusCreated
		}
		common.Write(w, status, map[string]string{"order_id": id, "pickup_point_id": o.PickupPointID, "code": code})
	})

	mux.HandleFunc("POST /redemptions", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Code  string `json:"code"`
			Point string `json:"pickup_point_id"`
		}
		if common.Decode(w, r, &body) != nil || strings.TrimSpace(body.Code) == "" || strings.TrimSpace(body.Point) == "" {
			common.Fail(w, 400, "invalid_request")
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		id, ok := s.alt.byCode[body.Code]
		if !ok {
			common.Fail(w, 404, "code_not_found")
			return
		}
		if _, err := s.point(body.Point); err != nil {
			respondError(w, err)
			return
		}
		o := s.state.Orders[id]
		switch {
		case o.PickupPointID != body.Point:
			common.Fail(w, 409, "pickup_point_mismatch")
		case s.alt.redeemed[id]:
			common.Fail(w, 409, "already_redeemed")
		case o.Status != "arrived":
			common.Fail(w, 409, "order_not_arrived")
		default:
			e := altEvent{Kind: "redeem", OrderID: id, PickupPointID: body.Point, Code: body.Code, RedeemedAt: time.Now().UTC().Format(time.RFC3339Nano)}
			if err := s.alt.append(e); err != nil {
				respondError(w, err)
				return
			}
			common.Write(w, 201, s.alt.records[len(s.alt.records)-1])
		}
	})

	mux.HandleFunc("GET /pickup-points/{id}/redemptions", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		page, size := 1, 20
		parse := func(name string, target *int, limit int) bool {
			if !q.Has(name) {
				return true
			}
			raw := q.Get(name)
			if raw == "" || strings.Trim(raw, "0123456789") != "" {
				return false
			}
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || (limit != 0 && n > limit) {
				return false
			}
			*target = n
			return true
		}
		date := q.Get("date")
		validDate := true
		if q.Has("date") {
			d, err := time.Parse("2006-01-02", date)
			validDate = err == nil && fmt.Sprintf("%04d-%02d-%02d", d.Year(), d.Month(), d.Day()) == date
		}
		if !validDate || !parse("page", &page, 0) || !parse("page_size", &size, 100) {
			common.Fail(w, 400, "invalid_request")
			return
		}
		id := r.PathValue("id")
		if _, err := s.point(id); err != nil {
			respondError(w, err)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		items := make([]altRecord, 0)
		total := 0
		for _, rec := range s.alt.records {
			if rec.PickupPointID != id || (date != "" && rec.RedeemedAt[:10] != date) {
				continue
			}
			if total/size == page-1 {
				items = append(items, rec)
			}
			total++
		}
		common.Write(w, 200, map[string]interface{}{"items": items, "total": total, "page": page, "page_size": size})
	})
}
