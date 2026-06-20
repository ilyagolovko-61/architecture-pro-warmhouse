package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Sensor struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Location string `json:"location"`
}

type TemperatureResponse struct {
	Value     float64   `json:"value"`
	Timestamp time.Time `json:"timestamp"`
	Location  string    `json:"location"`
	Status    string    `json:"status"`
}

type HeatingState struct {
	SensorID           int       `json:"sensorId"`
	Name               string    `json:"name"`
	Location           string    `json:"location"`
	PowerState         string    `json:"powerState"`
	TargetTemperature  *float64  `json:"targetTemperature,omitempty"`
	CurrentTemperature *float64  `json:"currentTemperature,omitempty"`
	Mode               string    `json:"mode,omitempty"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

type HeatingCommandRequest struct {
	CommandType       string   `json:"commandType"`
	TargetTemperature *float64 `json:"targetTemperature,omitempty"`
	TargetMode        string   `json:"targetMode,omitempty"`
	RequestedBy       string   `json:"requestedBy,omitempty"`
}

type HeatingCommandResponse struct {
	CommandID int          `json:"commandId"`
	SensorID  int          `json:"sensorId"`
	Status    string       `json:"status"`
	State     HeatingState `json:"state"`
}

type App struct {
	DB                *pgxpool.Pool
	HTTPClient        *http.Client
	SmartHomeAPIURL   string
	TemperatureAPIURL string
}

func main() {
	dbURL := getEnv("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/smarthome")
	pool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		log.Fatalf("unable to connect to database: %v", err)
	}
	defer pool.Close()

	if err := pool.Ping(context.Background()); err != nil {
		log.Fatalf("unable to ping database: %v", err)
	}

	app := &App{
		DB:                pool,
		HTTPClient:        &http.Client{Timeout: 10 * time.Second},
		SmartHomeAPIURL:   getEnv("SMART_HOME_API_URL", "http://app:8080"),
		TemperatureAPIURL: getEnv("TEMPERATURE_API_URL", "http://temperature-api:8081"),
	}

	if err := app.ensureSchema(context.Background()); err != nil {
		log.Fatalf("unable to initialize heating schema: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", app.healthHandler)
	mux.HandleFunc("/heating/devices/", app.heatingDeviceHandler)

	addr := getEnv("PORT", ":8082")
	log.Printf("heating-api starting on %s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatalf("heating-api failed: %v", err)
	}
}

func (a *App) ensureSchema(ctx context.Context) error {
	queries := []string{
		`CREATE TABLE IF NOT EXISTS heating_states (
			sensor_id INT PRIMARY KEY,
			power_state VARCHAR(20) NOT NULL DEFAULT 'off',
			target_temperature DOUBLE PRECISION,
			mode VARCHAR(30),
			updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS heating_commands (
			id SERIAL PRIMARY KEY,
			sensor_id INT NOT NULL,
			command_type VARCHAR(50) NOT NULL,
			target_power_state VARCHAR(20),
			target_temperature DOUBLE PRECISION,
			target_mode VARCHAR(30),
			status VARCHAR(20) NOT NULL DEFAULT 'completed',
			requested_by VARCHAR(100),
			requested_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
			completed_at TIMESTAMP WITH TIME ZONE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_heating_commands_sensor_id ON heating_commands(sensor_id)`,
	}

	for _, query := range queries {
		if _, err := a.DB.Exec(ctx, query); err != nil {
			return err
		}
	}

	return nil
}

func (a *App) healthHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *App) heatingDeviceHandler(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/heating/devices/")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}

	sensorID, err := strconv.Atoi(parts[0])
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid sensor ID"})
		return
	}

	switch {
	case r.Method == http.MethodGet && parts[1] == "state":
		a.getHeatingState(w, r, sensorID)
	case r.Method == http.MethodPost && parts[1] == "commands":
		a.createHeatingCommand(w, r, sensorID)
	default:
		http.NotFound(w, r)
	}
}

func (a *App) getHeatingState(w http.ResponseWriter, r *http.Request, sensorID int) {
	state, err := a.buildHeatingState(r.Context(), sensorID)
	if err != nil {
		writeAppError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, state)
}

func (a *App) createHeatingCommand(w http.ResponseWriter, r *http.Request, sensorID int) {
	var request HeatingCommandRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON body"})
		return
	}

	if err := validateCommand(request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	if _, err := a.fetchSensor(sensorID); err != nil {
		writeAppError(w, err)
		return
	}

	tx, err := a.DB.Begin(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(r.Context())

	commandID, err := a.insertCommand(r.Context(), tx, sensorID, request)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	if err := a.applyCommand(r.Context(), tx, sensorID, request); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	if _, err := tx.Exec(r.Context(),
		`UPDATE heating_commands SET status = 'completed', completed_at = NOW() WHERE id = $1`,
		commandID,
	); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	state, err := a.buildHeatingState(r.Context(), sensorID)
	if err != nil {
		writeAppError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, HeatingCommandResponse{
		CommandID: commandID,
		SensorID:  sensorID,
		Status:    "completed",
		State:     state,
	})
}

func (a *App) insertCommand(ctx context.Context, tx pgx.Tx, sensorID int, request HeatingCommandRequest) (int, error) {
	var targetPowerState *string
	switch request.CommandType {
	case "turn_on":
		value := "on"
		targetPowerState = &value
	case "turn_off":
		value := "off"
		targetPowerState = &value
	}

	var commandID int
	err := tx.QueryRow(ctx, `
		INSERT INTO heating_commands (
			sensor_id,
			command_type,
			target_power_state,
			target_temperature,
			target_mode,
			status,
			requested_by,
			requested_at
		)
		VALUES ($1, $2, $3, $4, $5, 'pending', $6, NOW())
		RETURNING id
	`, sensorID, request.CommandType, targetPowerState, request.TargetTemperature, nullableString(request.TargetMode), nullableString(request.RequestedBy)).Scan(&commandID)
	if err != nil {
		return 0, err
	}

	return commandID, nil
}

func (a *App) applyCommand(ctx context.Context, tx pgx.Tx, sensorID int, request HeatingCommandRequest) error {
	if err := ensureHeatingState(ctx, tx, sensorID); err != nil {
		return err
	}

	switch request.CommandType {
	case "turn_on":
		_, err := tx.Exec(ctx, `
			UPDATE heating_states
			SET power_state = 'on', updated_at = NOW()
			WHERE sensor_id = $1
		`, sensorID)
		return err
	case "turn_off":
		_, err := tx.Exec(ctx, `
			UPDATE heating_states
			SET power_state = 'off', updated_at = NOW()
			WHERE sensor_id = $1
		`, sensorID)
		return err
	case "set_target_temperature":
		_, err := tx.Exec(ctx, `
			UPDATE heating_states
			SET power_state = 'on', target_temperature = $2, updated_at = NOW()
			WHERE sensor_id = $1
		`, sensorID, request.TargetTemperature)
		return err
	case "set_mode":
		_, err := tx.Exec(ctx, `
			UPDATE heating_states
			SET mode = $2, updated_at = NOW()
			WHERE sensor_id = $1
		`, sensorID, request.TargetMode)
		return err
	default:
		return fmt.Errorf("unsupported command type: %s", request.CommandType)
	}
}

func ensureHeatingState(ctx context.Context, tx pgx.Tx, sensorID int) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO heating_states (sensor_id, power_state, updated_at)
		VALUES ($1, 'off', NOW())
		ON CONFLICT (sensor_id) DO NOTHING
	`, sensorID)
	return err
}

func (a *App) buildHeatingState(ctx context.Context, sensorID int) (HeatingState, error) {
	sensor, err := a.fetchSensor(sensorID)
	if err != nil {
		return HeatingState{}, err
	}

	if sensor.Type != "heating" {
		return HeatingState{}, appError{Status: http.StatusBadRequest, Message: "Sensor is not a heating device"}
	}

	if _, err := a.DB.Exec(ctx, `
		INSERT INTO heating_states (sensor_id, power_state, updated_at)
		VALUES ($1, 'off', NOW())
		ON CONFLICT (sensor_id) DO NOTHING
	`, sensorID); err != nil {
		return HeatingState{}, err
	}

	var state HeatingState
	state.SensorID = sensor.ID
	state.Name = sensor.Name
	state.Location = sensor.Location

	var mode *string
	err = a.DB.QueryRow(ctx, `
		SELECT power_state, target_temperature, mode, updated_at
		FROM heating_states
		WHERE sensor_id = $1
	`, sensorID).Scan(&state.PowerState, &state.TargetTemperature, &mode, &state.UpdatedAt)
	if err != nil {
		return HeatingState{}, err
	}

	if mode != nil {
		state.Mode = *mode
	}

	temp, err := a.fetchTemperature(sensorID)
	if err == nil {
		state.CurrentTemperature = &temp.Value
	}

	return state, nil
}

func (a *App) fetchSensor(sensorID int) (Sensor, error) {
	resp, err := a.HTTPClient.Get(fmt.Sprintf("%s/api/v1/sensors/%d", a.SmartHomeAPIURL, sensorID))
	if err != nil {
		return Sensor{}, appError{Status: http.StatusBadGateway, Message: fmt.Sprintf("Failed to fetch sensor from smart_home: %v", err)}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return Sensor{}, appError{Status: http.StatusNotFound, Message: "Sensor not found"}
	}

	if resp.StatusCode != http.StatusOK {
		return Sensor{}, appError{Status: http.StatusBadGateway, Message: fmt.Sprintf("Unexpected smart_home status code: %d", resp.StatusCode)}
	}

	var sensor Sensor
	if err := json.NewDecoder(resp.Body).Decode(&sensor); err != nil {
		return Sensor{}, appError{Status: http.StatusBadGateway, Message: fmt.Sprintf("Failed to decode sensor: %v", err)}
	}

	return sensor, nil
}

func (a *App) fetchTemperature(sensorID int) (TemperatureResponse, error) {
	resp, err := a.HTTPClient.Get(fmt.Sprintf("%s/temperature/%d", a.TemperatureAPIURL, sensorID))
	if err != nil {
		return TemperatureResponse{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return TemperatureResponse{}, fmt.Errorf("unexpected temperature-api status code: %d", resp.StatusCode)
	}

	var temperature TemperatureResponse
	if err := json.NewDecoder(resp.Body).Decode(&temperature); err != nil {
		return TemperatureResponse{}, err
	}

	return temperature, nil
}

func validateCommand(request HeatingCommandRequest) error {
	switch request.CommandType {
	case "turn_on", "turn_off":
		return nil
	case "set_target_temperature":
		if request.TargetTemperature == nil {
			return errors.New("targetTemperature is required for set_target_temperature")
		}
		return nil
	case "set_mode":
		if request.TargetMode == "" {
			return errors.New("targetMode is required for set_mode")
		}
		return nil
	default:
		return fmt.Errorf("unsupported commandType: %s", request.CommandType)
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		log.Printf("failed to write response: %v", err)
	}
}

func writeAppError(w http.ResponseWriter, err error) {
	var appErr appError
	if errors.As(err, &appErr) {
		writeJSON(w, appErr.Status, map[string]string{"error": appErr.Message})
		return
	}

	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
}

type appError struct {
	Status  int
	Message string
}

func (e appError) Error() string {
	return e.Message
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func getEnv(key, defaultValue string) string {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	return value
}
