package taiyiflow

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestGetServiceConfigParsesLicense 验证 /config license 授权摘要字段解析。
func TestGetServiceConfigParsesLicense(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != backendAPIPath("/config") {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		fmt.Fprint(writer, `{"feature_flags":{},"license":{"start_time":"2026-01-01T00:00:00","end_time":"2027-01-01T00:00:00","user_limit":2,"user_count":2,"terminal_limit":6,"expired":false}}`)
	}))
	defer server.Close()

	client := NewClient(server.URL, "")
	config, err := client.GetServiceConfig(context.Background())
	if err != nil {
		t.Fatalf("expected GetServiceConfig to succeed, got %v", err)
	}
	if config.License == nil {
		t.Fatal("expected license summary to be parsed")
	}
	license := config.License
	if license.UserLimit != 2 || license.UserCount != 2 || license.TerminalLimit != 6 || license.Expired {
		t.Fatalf("unexpected license values: %#v", license)
	}
	if license.StartTime == nil || license.StartTime.Year() != 2026 || license.StartTime.Month() != time.January {
		t.Fatalf("unexpected license start time: %#v", license.StartTime)
	}
	if license.EndTime == nil || license.EndTime.Year() != 2027 {
		t.Fatalf("unexpected license end time: %#v", license.EndTime)
	}
}

// TestGetServiceConfigWithoutLicense 验证旧后端不下发 license 时保持 nil。
func TestGetServiceConfigWithoutLicense(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != backendAPIPath("/config") {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		fmt.Fprint(writer, `{"feature_flags":{},"max_file_size_upload":100}`)
	}))
	defer server.Close()

	client := NewClient(server.URL, "")
	config, err := client.GetServiceConfig(context.Background())
	if err != nil {
		t.Fatalf("expected GetServiceConfig to succeed, got %v", err)
	}
	if config.License != nil {
		t.Fatalf("expected nil license for legacy backend, got %#v", config.License)
	}
}

// TestGetServiceConfigParsesNullLicenseTimes 验证永久授权（end_time=null）与未知开始时间。
func TestGetServiceConfigParsesNullLicenseTimes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != backendAPIPath("/config") {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		fmt.Fprint(writer, `{"feature_flags":{},"license":{"start_time":null,"end_time":null,"user_limit":-1,"user_count":3,"terminal_limit":-1,"expired":false}}`)
	}))
	defer server.Close()

	client := NewClient(server.URL, "")
	config, err := client.GetServiceConfig(context.Background())
	if err != nil {
		t.Fatalf("expected GetServiceConfig to succeed, got %v", err)
	}
	if config.License == nil {
		t.Fatal("expected license summary to be parsed")
	}
	if config.License.StartTime != nil || config.License.EndTime != nil {
		t.Fatalf("expected nil license times, got %#v", config.License)
	}
	if config.License.UserLimit != -1 || config.License.TerminalLimit != -1 {
		t.Fatalf("expected unlimited license values, got %#v", config.License)
	}
}
