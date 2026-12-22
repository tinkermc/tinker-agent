package mc

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsUPnPCommand(t *testing.T) {
	cases := []struct {
		cmd  string
		want bool
	}{
		{"/UPnP enable", true},
		{"UPnP status", true},
		{"/upnp disable", true},
		{"  upnp   help ", true},
		{"say hello", false},
		{"/stop", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isUPnPCommand(tc.cmd); got != tc.want {
			t.Errorf("isUPnPCommand(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

func TestParseSSDPLocation(t *testing.T) {
	resp := "HTTP/1.1 200 OK\r\n" +
		"CACHE-CONTROL: max-age=1800\r\n" +
		"location: http://192.168.1.1:5000/rootDesc.xml\r\n" +
		"ST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\n\r\n"
	got := parseSSDPLocation(resp)
	want := "http://192.168.1.1:5000/rootDesc.xml"
	if got != want {
		t.Fatalf("parseSSDPLocation = %q, want %q", got, want)
	}
}

func TestFindWANService(t *testing.T) {
	doc := `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
  <device>
    <deviceType>urn:schemas-upnp-org:device:InternetGatewayDevice:1</deviceType>
    <deviceList>
      <device>
        <deviceType>urn:schemas-upnp-org:device:WANDevice:1</deviceType>
        <deviceList>
          <device>
            <deviceType>urn:schemas-upnp-org:device:WANConnectionDevice:1</deviceType>
            <serviceList>
              <service>
                <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
                <controlURL>/ctl/IPConn</controlURL>
              </service>
            </serviceList>
          </device>
        </deviceList>
      </device>
    </deviceList>
  </device>
</root>`

	var root xmlRoot
	if err := xml.Unmarshal([]byte(doc), &root); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	svc, ok := findWANService(root.Device)
	if !ok {
		t.Fatal("expected to find WANIPConnection service")
	}
	if svc.ControlURL != "/ctl/IPConn" {
		t.Fatalf("ControlURL = %q, want /ctl/IPConn", svc.ControlURL)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestUPnPCommandsPublishConsoleResults(t *testing.T) {
	tmp := t.TempDir()
	id := "survival"
	dir := filepath.Join(tmp, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server.properties"), []byte("server-port=25566\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mapped := false
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		action := r.Header.Get("SOAPAction")
		var status = http.StatusOK
		var body string

		switch {
		case strings.Contains(action, "AddPortMapping"):
			mapped = true
			body = `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:AddPortMappingResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1"/></s:Body></s:Envelope>`
		case strings.Contains(action, "GetExternalIPAddress"):
			body = `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetExternalIPAddressResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1"><NewExternalIPAddress>203.0.113.42</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`
		case strings.Contains(action, "GetSpecificPortMappingEntry"):
			if !mapped {
				status = http.StatusInternalServerError
				body = `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><s:Fault><detail><UPnPError><errorCode>714</errorCode><errorDescription>NoSuchEntryInArray</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`
			} else {
				body = `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetSpecificPortMappingEntryResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1"><NewInternalPort>25566</NewInternalPort><NewInternalClient>192.168.1.50</NewInternalClient><NewEnabled>1</NewEnabled><NewPortMappingDescription>Tinker MC (survival)</NewPortMappingDescription><NewLeaseDuration>0</NewLeaseDuration></u:GetSpecificPortMappingEntryResponse></s:Body></s:Envelope>`
			}
		case strings.Contains(action, "DeletePortMapping"):
			mapped = false
			body = `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:DeletePortMappingResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1"/></s:Body></s:Envelope>`
		}

		return &http.Response{
			StatusCode: status,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     make(http.Header),
		}, nil
	})

	origTransport := http.DefaultTransport
	http.DefaultTransport = rt
	defer func() { http.DefaultTransport = origTransport }()

	origDiscover := discoverGateway
	discoverGateway = func(ctx context.Context) (*upnpGateway, error) {
		return &upnpGateway{
			location:    "http://192.168.1.1:5000/rootDesc.xml",
			controlURL:  "http://192.168.1.1:5000/ctl/IPConn",
			serviceType: "urn:schemas-upnp-org:service:WANIPConnection:1",
			localIP:     "192.168.1.50",
		}, nil
	}
	defer func() { discoverGateway = origDiscover }()

	m := NewManager(tmp, "java")
	_, lines, stop, err := m.Watch(id)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	waitFor := func(substr string) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case line := <-lines:
				if strings.Contains(line, substr) {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for console line containing %q", substr)
			}
		}
	}

	if err := m.Send(id, "/UPnP enable"); err != nil {
		t.Fatalf("Send(/UPnP enable): %v", err)
	}
	waitFor("Enabled! Forwarded port 25566 (TCP) -> 192.168.1.50:25566")
	waitFor("Public address: 203.0.113.42:25566")

	if !loadSettings(dir, id).UPnPEnabled {
		t.Fatal("expected UPnPEnabled=true in tinker.json")
	}

	if err := m.Send(id, "UPnP status"); err != nil {
		t.Fatalf("Send(UPnP status): %v", err)
	}
	waitFor("Port 25566 (TCP): active -> 192.168.1.50:25566")

	if err := m.Send(id, "/UPnP disable"); err != nil {
		t.Fatalf("Send(/UPnP disable): %v", err)
	}
	waitFor("Disabled! Removed UPnP forwarding for port 25566.")

	if loadSettings(dir, id).UPnPEnabled {
		t.Fatal("expected UPnPEnabled=false in tinker.json")
	}
}
