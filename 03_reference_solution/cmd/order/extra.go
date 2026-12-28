package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"pickupdemo/internal/common"
)

type Redemption struct {
	OrderID       string `json:"order_id"`
	PickupPointID string `json:"pickup_point_id"`
	Code          string `json:"code"`
	RedeemedAt    string `json:"redeemed_at"`
}

func (s *Service) registerExtra(mux *http.ServeMux) {
	mux.HandleFunc("POST /orders/{id}/redemption-code", s.generateCode)
	mux.HandleFunc("POST /redemptions", s.redeem)
	mux.HandleFunc("GET /pickup-points/{id}/redemptions", s.listRedemptions)
}

func (s *Service) generateCode(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.PathValue("id")
	o, ok := s.state.Orders[id]
	if !ok {
		common.Fail(w, 404, "order_not_found")
		return
	}
	switch o.Status {
	case "pending":
		common.Fail(w, 409, "order_not_arrived")
		return
	case "redeemed":
		common.Fail(w, 409, "already_redeemed")
		return
	}
	if _, err := s.point(o.PickupPointID); err != nil {
		respondError(w, err)
		return
	}
	status := 200
	code := s.state.Codes[id]
	if code == "" {
		used := map[string]bool{}
		for _, c := range s.state.Codes {
			used[c] = true
		}
		for {
			code = strings.ToUpper(randomID(8))
			if !used[code] {
				break
			}
		}
		next := common.Clone(s.state)
		if next.Codes == nil {
			next.Codes = map[string]string{}
		}
		next.Codes[id] = code
		if err := s.commit(next); err != nil {
			respondError(w, err)
			return
		}
		status = 201
	}
	common.Write(w, status, map[string]string{"order_id": id, "pickup_point_id": o.PickupPointID, "code": code})
}

func (s *Service) redeem(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code          string `json:"code"`
		PickupPointID string `json:"pickup_point_id"`
	}
	if err := common.Decode(w, r, &in); err != nil || strings.TrimSpace(in.Code) == "" || strings.TrimSpace(in.PickupPointID) == "" {
		common.Fail(w, 400, "invalid_request")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	orderID := ""
	for id, code := range s.state.Codes {
		if code == in.Code {
			orderID = id
			break
		}
	}
	if orderID == "" {
		common.Fail(w, 404, "code_not_found")
		return
	}
	if _, err := s.point(in.PickupPointID); err != nil {
		respondError(w, err)
		return
	}
	o := s.state.Orders[orderID]
	if o.PickupPointID != in.PickupPointID {
		common.Fail(w, 409, "pickup_point_mismatch")
		return
	}
	if o.Status == "redeemed" {
		common.Fail(w, 409, "already_redeemed")
		return
	}
	if o.Status != "arrived" {
		common.Fail(w, 409, "order_not_arrived")
		return
	}
	rec := Redemption{OrderID: orderID, PickupPointID: in.PickupPointID, Code: in.Code, RedeemedAt: time.Now().UTC().Format(time.RFC3339)}
	next := common.Clone(s.state)
	o.Status = "redeemed"
	next.Orders[orderID] = o
	next.Redemptions = append(next.Redemptions, rec)
	if err := s.commit(next); err != nil {
		respondError(w, err)
		return
	}
	common.Write(w, 201, rec)
}

func positive(r *http.Request, key string, def, max int) (int, error) {
	q := r.URL.Query()
	if !q.Has(key) {
		return def, nil
	}
	v := q.Get(key)
	if v == "" {
		return 0, bad(400, "invalid_request")
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return 0, bad(400, "invalid_request")
		}
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || (max > 0 && n > max) {
		return 0, bad(400, "invalid_request")
	}
	return n, nil
}

func (s *Service) listRedemptions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	date := q.Get("date")
	if q.Has("date") {
		t, err := time.Parse("2006-01-02", date)
		if err != nil || t.Format("2006-01-02") != date {
			common.Fail(w, 400, "invalid_request")
			return
		}
	}
	page, err := positive(r, "page", 1, 0)
	if err != nil {
		respondError(w, err)
		return
	}
	size, err := positive(r, "page_size", 20, 100)
	if err != nil {
		respondError(w, err)
		return
	}
	id := r.PathValue("id")
	if _, err := s.point(id); err != nil {
		respondError(w, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all := []Redemption{}
	for _, rec := range s.state.Redemptions {
		if rec.PickupPointID == id && (date == "" || strings.HasPrefix(rec.RedeemedAt, date+"T")) {
			all = append(all, rec)
		}
	}
	items := []Redemption{}
	// Compare before multiplying to avoid integer overflow for huge pages.
	if page-1 <= len(all)/size {
		start := (page - 1) * size
		if start < len(all) {
			end := start + size
			if end > len(all) {
				end = len(all)
			}
			items = append(items, all[start:end]...)
		}
	}
	common.Write(w, 200, map[string]any{"items": items, "total": len(all), "page": page, "page_size": size})
}
