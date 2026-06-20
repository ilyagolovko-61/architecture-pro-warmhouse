package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// HeatingService handles requests to the heating control microservice.
type HeatingService struct {
	BaseURL    string
	HTTPClient *http.Client
}

type HeatingCommandRequest struct {
	CommandType       string   `json:"commandType" binding:"required"`
	TargetTemperature *float64 `json:"targetTemperature,omitempty"`
	TargetMode        string   `json:"targetMode,omitempty"`
	RequestedBy       string   `json:"requestedBy,omitempty"`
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

type HeatingCommandResponse struct {
	CommandID int          `json:"commandId"`
	SensorID  int          `json:"sensorId"`
	Status    string       `json:"status"`
	State     HeatingState `json:"state"`
}

func NewHeatingService(baseURL string) *HeatingService {
	return &HeatingService{
		BaseURL: baseURL,
		HTTPClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

func (s *HeatingService) GetState(sensorID int) (*HeatingState, error) {
	requestURL := fmt.Sprintf("%s/heating/devices/%s/state", s.BaseURL, url.PathEscape(fmt.Sprintf("%d", sensorID)))

	resp, err := s.HTTPClient.Get(requestURL)
	if err != nil {
		return nil, fmt.Errorf("error fetching heating state: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code from heating service: %d", resp.StatusCode)
	}

	var state HeatingState
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		return nil, fmt.Errorf("error decoding heating state: %w", err)
	}

	return &state, nil
}

func (s *HeatingService) CreateCommand(sensorID int, command HeatingCommandRequest) (*HeatingCommandResponse, error) {
	body, err := json.Marshal(command)
	if err != nil {
		return nil, fmt.Errorf("error encoding heating command: %w", err)
	}

	requestURL := fmt.Sprintf("%s/heating/devices/%s/commands", s.BaseURL, url.PathEscape(fmt.Sprintf("%d", sensorID)))
	resp, err := s.HTTPClient.Post(requestURL, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("error creating heating command: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code from heating service: %d", resp.StatusCode)
	}

	var commandResp HeatingCommandResponse
	if err := json.NewDecoder(resp.Body).Decode(&commandResp); err != nil {
		return nil, fmt.Errorf("error decoding heating command response: %w", err)
	}

	return &commandResp, nil
}
