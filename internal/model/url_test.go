package model

import (
	"encoding/json"
	"testing"
	"time"
)

func TestURL_JSONRoundTrip(t *testing.T) {
	qrKey := "qr/abc.png"
	original := URL{
		ID:          1,
		ShortCode:   "abc1234",
		OriginalURL: "https://example.com",
		CreatedAt:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		ClickCount:  42,
		QRS3Key:     &qrKey,
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("failed to marshal: %v", err)
	}

	var decoded URL
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if decoded.ShortCode != original.ShortCode {
		t.Errorf("ShortCode: expected %s, got %s", original.ShortCode, decoded.ShortCode)
	}
	if decoded.OriginalURL != original.OriginalURL {
		t.Errorf("OriginalURL: expected %s, got %s", original.OriginalURL, decoded.OriginalURL)
	}
	if decoded.ClickCount != original.ClickCount {
		t.Errorf("ClickCount: expected %d, got %d", original.ClickCount, decoded.ClickCount)
	}
	if decoded.QRS3Key == nil || *decoded.QRS3Key != qrKey {
		t.Errorf("QRS3Key: expected %s, got %v", qrKey, decoded.QRS3Key)
	}
}

func TestURL_QRS3Key_OmitEmpty(t *testing.T) {
	url := URL{
		ID:          1,
		ShortCode:   "abc1234",
		OriginalURL: "https://example.com",
		QRS3Key:     nil,
	}

	data, err := json.Marshal(url)
	if err != nil {
		t.Fatalf("failed to marshal: %v", err)
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("failed to unmarshal to map: %v", err)
	}

	if _, exists := m["qr_s3_key"]; exists {
		t.Error("expected qr_s3_key to be omitted when nil")
	}
}

func TestURLAnalytic_JSONRoundTrip(t *testing.T) {
	original := URLAnalytic{
		ID:        1,
		ShortCode: "abc1234",
		IPAddress: "192.168.1.1",
		UserAgent: "Mozilla/5.0",
		ClickedAt: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("failed to marshal: %v", err)
	}

	var decoded URLAnalytic
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if decoded.ShortCode != original.ShortCode {
		t.Errorf("ShortCode: expected %s, got %s", original.ShortCode, decoded.ShortCode)
	}
	if decoded.IPAddress != original.IPAddress {
		t.Errorf("IPAddress: expected %s, got %s", original.IPAddress, decoded.IPAddress)
	}
}

func TestShortenRequest_JSONRoundTrip(t *testing.T) {
	original := ShortenRequest{URL: "https://example.com"}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("failed to marshal: %v", err)
	}

	var decoded ShortenRequest
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if decoded.URL != original.URL {
		t.Errorf("URL: expected %s, got %s", original.URL, decoded.URL)
	}
}

func TestShortenResponse_JSONRoundTrip(t *testing.T) {
	original := ShortenResponse{
		ShortCode:   "abc1234",
		ShortURL:    "https://short.test/abc1234",
		OriginalURL: "https://example.com",
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("failed to marshal: %v", err)
	}

	var decoded ShortenResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if decoded.ShortCode != original.ShortCode {
		t.Errorf("ShortCode: expected %s, got %s", original.ShortCode, decoded.ShortCode)
	}
	if decoded.ShortURL != original.ShortURL {
		t.Errorf("ShortURL: expected %s, got %s", original.ShortURL, decoded.ShortURL)
	}
}

func TestAnalyticsEvent_JSONRoundTrip(t *testing.T) {
	original := AnalyticsEvent{
		ShortCode: "abc1234",
		IPAddress: "10.0.0.1",
		UserAgent: "curl/7.0",
		ClickedAt: time.Date(2026, 6, 15, 10, 30, 0, 0, time.UTC),
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("failed to marshal: %v", err)
	}

	var decoded AnalyticsEvent
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if decoded.ShortCode != original.ShortCode {
		t.Errorf("ShortCode: expected %s, got %s", original.ShortCode, decoded.ShortCode)
	}
	if decoded.IPAddress != original.IPAddress {
		t.Errorf("IPAddress: expected %s, got %s", original.IPAddress, decoded.IPAddress)
	}
	if !decoded.ClickedAt.Equal(original.ClickedAt) {
		t.Errorf("ClickedAt: expected %v, got %v", original.ClickedAt, decoded.ClickedAt)
	}
}
