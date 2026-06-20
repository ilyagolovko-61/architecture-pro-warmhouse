package main

import (
	"encoding/json"
	"log"
	"math/rand"
	"net/http"
	"os"
	"strings"
	"time"
)

type TemperatureResponse struct {
	Value       float64   `json:"value"`
	Unit        string    `json:"unit"`
	Timestamp   time.Time `json:"timestamp"`
	Location    string    `json:"location"`
	Status      string    `json:"status"`
	SensorID    string    `json:"sensor_id"`
	SensorType  string    `json:"sensor_type"`
	Description string    `json:"description"`
}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", healthHandler)
	mux.HandleFunc("/temperature", temperatureHandler)
	mux.HandleFunc("/temperature/", temperatureByIDHandler)

	addr := getEnv("PORT", ":8081")
	log.Printf("temperature-api starting on %s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatalf("temperature-api failed: %v", err)
	}
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func temperatureHandler(w http.ResponseWriter, r *http.Request) {
	location := r.URL.Query().Get("location")
	sensorID := r.URL.Query().Get("sensorId")
	writeJSON(w, http.StatusOK, buildTemperatureResponse(location, sensorID))
}

func temperatureByIDHandler(w http.ResponseWriter, r *http.Request) {
	sensorID := strings.TrimPrefix(r.URL.Path, "/temperature/")
	if sensorID == "" {
		http.NotFound(w, r)
		return
	}

	writeJSON(w, http.StatusOK, buildTemperatureResponse("", sensorID))
}

func buildTemperatureResponse(location, sensorID string) TemperatureResponse {
	if location == "" {
		switch sensorID {
		case "1":
			location = "Living Room"
		case "2":
			location = "Bedroom"
		case "3":
			location = "Kitchen"
		default:
			location = "Unknown"
		}
	}

	if sensorID == "" {
		switch location {
		case "Living Room":
			sensorID = "1"
		case "Bedroom":
			sensorID = "2"
		case "Kitchen":
			sensorID = "3"
		default:
			sensorID = "0"
		}
	}

	value := 18 + rand.Float64()*10
	status := "active"
	if value < 19 || value > 26 {
		status = "warning"
	}

	return TemperatureResponse{
		Value:       float64(int(value*10)) / 10,
		Unit:        "C",
		Timestamp:   time.Now().UTC(),
		Location:    location,
		Status:      status,
		SensorID:    sensorID,
		SensorType:  "temperature",
		Description: "Random temperature value",
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		log.Printf("failed to write response: %v", err)
	}
}

func getEnv(key, defaultValue string) string {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	return value
}
