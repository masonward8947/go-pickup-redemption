package main

import (
	"log"
	"net/http"
	"os"

	"pickupdemo/internal/common"
)

func handler(points []common.Point) http.Handler {
	mux := http.NewServeMux()
	sorted := common.SortedPoints(points)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		common.Write(w, 200, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /pickup-points", func(w http.ResponseWriter, r *http.Request) {
		common.Write(w, 200, map[string]any{"pickup_points": sorted})
	})
	mux.HandleFunc("GET /pickup-points/{id}", func(w http.ResponseWriter, r *http.Request) {
		for _, p := range sorted {
			if p.ID == r.PathValue("id") {
				common.Write(w, 200, p)
				return
			}
		}
		common.Fail(w, 404, "pickup_point_not_found")
	})
	return mux
}

func main() {
	seed, err := common.LoadSeed()
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
	log.Fatal(http.ListenAndServe("127.0.0.1:"+common.Env("PICKUP_PORT", "8081"), handler(seed.PickupPoints)))
}
