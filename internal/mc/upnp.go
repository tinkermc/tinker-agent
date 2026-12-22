package mc

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ErrNoUPnPGateway = errors.New("no UPnP gateway found on the network (is UPnP enabled on your router?)")
	ErrMappingNotSet = errors.New("port mapping does not exist")
)

type upnpGateway struct {
	location    string
	controlURL  string
	serviceType string
	localIP     string
}

type upnpMapping struct {
	InternalClient string
	InternalPort   int
	Enabled        bool
	Description    string
	LeaseDuration  int
}

type upnpStatus struct {
	GatewayLocation string
	LocalIP         string
	ExternalIP      string
	Port            int
	Protocol        string
	Mapped          bool
	Mapping         *upnpMapping
}

// discoverUPnP finds a UPnP Internet Gateway Device on the local network.
func discoverUPnP(ctx context.Context) (*upnpGateway, error) {
	locations, err := ssdpDiscover(ctx, 2500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if len(locations) == 0 {
		return nil, ErrNoUPnPGateway
	}

	client := &http.Client{Timeout: 3 * time.Second}
	var lastErr error
	for _, loc := range locations {
		gw, err := fetchGatewayDescription(ctx, client, loc)
		if err == nil {
			return gw, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, fmt.Errorf("found UPnP device(s) but none expose a WANIPConnection/WANPPPConnection service: %w", lastErr)
	}
	return nil, ErrNoUPnPGateway
}

func ssdpDiscover(ctx context.Context, timeout time.Duration) ([]string, error) {
	mcastAddr, err := net.ResolveUDPAddr("udp4", "239.255.255.250:1900")
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, fmt.Errorf("open UDP socket for UPnP discovery: %w", err)
	}
	defer conn.Close()

	targets := []string{
		"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
		"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
		"urn:schemas-upnp-org:service:WANIPConnection:1",
		"urn:schemas-upnp-org:service:WANPPPConnection:1",
	}
	for _, st := range targets {
		req := fmt.Sprintf(
			"M-SEARCH * HTTP/1.1\r\n"+
				"HOST: 239.255.255.250:1900\r\n"+
				"MAN: \"ssdp:discover\"\r\n"+
				"MX: 2\r\n"+
				"ST: %s\r\n"+
				"\r\n", st)
		_, _ = conn.WriteToUDP([]byte(req), mcastAddr)
	}

	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetReadDeadline(deadline)

	seen := map[string]bool{}
	var locations []string
	buf := make([]byte, 4096)
	for {
		if ctx.Err() != nil {
			break
		}
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		if loc := parseSSDPLocation(string(buf[:n])); loc != "" && !seen[loc] {
			seen[loc] = true
			locations = append(locations, loc)
		}
	}
	return locations, nil
}

func parseSSDPLocation(resp string) string {
	for _, line := range strings.Split(resp, "\n") {
		line = strings.TrimSpace(line)
		if len(line) > 9 && strings.EqualFold(line[:9], "LOCATION:") {
			return strings.TrimSpace(line[9:])
		}
	}
	return ""
}

type xmlRoot struct {
	URLBase string    `xml:"URLBase"`
	Device  xmlDevice `xml:"device"`
}

type xmlDevice struct {
	DeviceType  string       `xml:"deviceType"`
	ServiceList []xmlService `xml:"serviceList>service"`
	DeviceList  []xmlDevice  `xml:"deviceList>device"`
}

type xmlService struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

func fetchGatewayDescription(ctx context.Context, client *http.Client, location string) (*upnpGateway, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, location)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}

	var root xmlRoot
	if err := xml.Unmarshal(body, &root); err != nil {
		return nil, fmt.Errorf("parse UPnP description: %w", err)
	}

	svc, ok := findWANService(root.Device)
	if !ok {
		return nil, errors.New("no WANIPConnection or WANPPPConnection service in device")
	}

	baseStr := strings.TrimSpace(root.URLBase)
	if baseStr == "" {
		baseStr = location
	}
	baseURL, err := url.Parse(baseStr)
	if err != nil {
		return nil, err
	}
	ctrlRef, err := url.Parse(strings.TrimSpace(svc.ControlURL))
	if err != nil {
		return nil, err
	}
	ctrlURL := baseURL.ResolveReference(ctrlRef)

	localIP, err := outboundIPFor(ctrlURL.Host)
	if err != nil {
		return nil, err
	}

	return &upnpGateway{
		location:    location,
		controlURL:  ctrlURL.String(),
		serviceType: strings.TrimSpace(svc.ServiceType),
		localIP:     localIP,
	}, nil
}

func findWANService(dev xmlDevice) (xmlService, bool) {
	preferred := []string{
		"urn:schemas-upnp-org:service:WANIPConnection:1",
		"urn:schemas-upnp-org:service:WANIPConnection:2",
		"urn:schemas-upnp-org:service:WANPPPConnection:1",
	}
	for _, want := range preferred {
		for _, s := range dev.ServiceList {
			if strings.EqualFold(strings.TrimSpace(s.ServiceType), want) && strings.TrimSpace(s.ControlURL) != "" {
				return s, true
			}
		}
	}
	for _, sub := range dev.DeviceList {
		if svc, ok := findWANService(sub); ok {
			return svc, true
		}
	}
	return xmlService{}, false
}

func outboundIPFor(hostPort string) (string, error) {
	if !strings.Contains(hostPort, ":") {
		hostPort += ":80"
	}
	conn, err := net.Dial("udp4", hostPort)
	if err != nil {
		return "", fmt.Errorf("determine local IP for %s: %w", hostPort, err)
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.IP == nil {
		return "", errors.New("could not determine local IPv4 address")
	}
	return addr.IP.String(), nil
}

func (g *upnpGateway) soapCall(ctx context.Context, action, innerXML string) ([]byte, int, error) {
	envelope := fmt.Sprintf(
		`<?xml version="1.0" encoding="utf-8"?>`+
			`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">`+
			`<s:Body>`+
			`<u:%s xmlns:u="%s">%s</u:%s>`+
			`</s:Body>`+
			`</s:Envelope>`,
		action, g.serviceType, innerXML, action,
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.controlURL, bytes.NewBufferString(envelope))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", fmt.Sprintf(`"%s#%s"`, g.serviceType, action))

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		code, desc := parseSOAPFault(body)
		if code != 0 {
			return body, code, fmt.Errorf("UPnP error %d: %s", code, desc)
		}
		return body, 0, fmt.Errorf("UPnP HTTP %d", resp.StatusCode)
	}
	return body, 0, nil
}

type soapFault struct {
	ErrorCode        int    `xml:"Body>Fault>detail>UPnPError>errorCode"`
	ErrorDescription string `xml:"Body>Fault>detail>UPnPError>errorDescription"`
}

func parseSOAPFault(body []byte) (int, string) {
	var f soapFault
	if err := xml.Unmarshal(body, &f); err != nil {
		return 0, ""
	}
	return f.ErrorCode, strings.TrimSpace(f.ErrorDescription)
}

func (g *upnpGateway) GetExternalIP(ctx context.Context) (string, error) {
	body, _, err := g.soapCall(ctx, "GetExternalIPAddress", "")
	if err != nil {
		return "", err
	}
	var out struct {
		IP string `xml:"Body>GetExternalIPAddressResponse>NewExternalIPAddress"`
	}
	if err := xml.Unmarshal(body, &out); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.IP), nil
}

func (g *upnpGateway) AddPortMapping(ctx context.Context, port int, proto, desc string) error {
	err := g.addPortMappingWithLease(ctx, port, proto, desc, 0)
	if err != nil {
		// Some IGDv2 routers reject LeaseDuration=0 (OnlyPermanentLeasesSupported).
		// Retry with a 24-hour lease.
		if retryErr := g.addPortMappingWithLease(ctx, port, proto, desc, 86400); retryErr == nil {
			return nil
		}
	}
	return err
}

func (g *upnpGateway) addPortMappingWithLease(ctx context.Context, port int, proto, desc string, leaseSec int) error {
	args := fmt.Sprintf(
		`<NewRemoteHost></NewRemoteHost>`+
			`<NewExternalPort>%d</NewExternalPort>`+
			`<NewProtocol>%s</NewProtocol>`+
			`<NewInternalPort>%d</NewInternalPort>`+
			`<NewInternalClient>%s</NewInternalClient>`+
			`<NewEnabled>1</NewEnabled>`+
			`<NewPortMappingDescription>%s</NewPortMappingDescription>`+
			`<NewLeaseDuration>%d</NewLeaseDuration>`,
		port, proto, port, g.localIP, xmlEscape(desc), leaseSec,
	)
	_, _, err := g.soapCall(ctx, "AddPortMapping", args)
	return err
}

func (g *upnpGateway) DeletePortMapping(ctx context.Context, port int, proto string) error {
	args := fmt.Sprintf(
		`<NewRemoteHost></NewRemoteHost>`+
			`<NewExternalPort>%d</NewExternalPort>`+
			`<NewProtocol>%s</NewProtocol>`,
		port, proto,
	)
	_, code, err := g.soapCall(ctx, "DeletePortMapping", args)
	if code == 714 {
		return ErrMappingNotSet
	}
	return err
}

func (g *upnpGateway) GetSpecificPortMappingEntry(ctx context.Context, port int, proto string) (*upnpMapping, error) {
	args := fmt.Sprintf(
		`<NewRemoteHost></NewRemoteHost>`+
			`<NewExternalPort>%d</NewExternalPort>`+
			`<NewProtocol>%s</NewProtocol>`,
		port, proto,
	)
	body, code, err := g.soapCall(ctx, "GetSpecificPortMappingEntry", args)
	if err != nil {
		if code == 714 {
			return nil, ErrMappingNotSet
		}
		return nil, err
	}
	var out struct {
		InternalPort   string `xml:"Body>GetSpecificPortMappingEntryResponse>NewInternalPort"`
		InternalClient string `xml:"Body>GetSpecificPortMappingEntryResponse>NewInternalClient"`
		Enabled        string `xml:"Body>GetSpecificPortMappingEntryResponse>NewEnabled"`
		Description    string `xml:"Body>GetSpecificPortMappingEntryResponse>NewPortMappingDescription"`
		LeaseDuration  string `xml:"Body>GetSpecificPortMappingEntryResponse>NewLeaseDuration"`
	}
	if err := xml.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	intPort, _ := strconv.Atoi(strings.TrimSpace(out.InternalPort))
	lease, _ := strconv.Atoi(strings.TrimSpace(out.LeaseDuration))
	return &upnpMapping{
		InternalClient: strings.TrimSpace(out.InternalClient),
		InternalPort:   intPort,
		Enabled:        strings.TrimSpace(out.Enabled) == "1",
		Description:    strings.TrimSpace(out.Description),
		LeaseDuration:  lease,
	}, nil
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// discoverGateway is a hook for tests; in production it calls discoverUPnP.
var discoverGateway = discoverUPnP

func isUPnPCommand(command string) bool {
	fields := strings.Fields(strings.TrimSpace(command))
	if len(fields) == 0 {
		return false
	}
	head := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	return head == "upnp"
}

func (m *Manager) handleUPnPCommand(id, dir string, s *server, command string) {
	fields := strings.Fields(strings.TrimSpace(command))
	sub := "help"
	if len(fields) >= 2 {
		sub = strings.ToLower(fields[1])
	}
	proto := "TCP"
	if len(fields) >= 3 {
		switch strings.ToUpper(fields[2]) {
		case "TCP", "UDP", "BOTH":
			proto = strings.ToUpper(fields[2])
		}
	}

	switch sub {
	case "enable", "on", "start", "refresh", "renew":
		m.enableUPnPForServer(id, dir, s, proto)
	case "disable", "off", "stop", "remove", "delete":
		m.disableUPnPForServer(id, dir, s, proto)
	case "status", "info", "check":
		m.statusUPnPForServer(id, dir, s, proto)
	case "help", "?":
		s.publish("[Tinker UPnP] Commands: /upnp enable [tcp|udp|both] | /upnp disable | /upnp status | /upnp refresh | /upnp help")
	default:
		s.publish(fmt.Sprintf("[Tinker UPnP] Unknown subcommand %q. Use: /upnp enable | disable | status | refresh | help", sub))
	}
}

func protocolsFor(proto string) []string {
	if proto == "BOTH" {
		return []string{"TCP", "UDP"}
	}
	if proto == "UDP" {
		return []string{"UDP"}
	}
	return []string{"TCP"}
}

func (m *Manager) enableUPnPForServer(id, dir string, s *server, proto string) {
	port := readPort(dir)
	s.publish(fmt.Sprintf("[Tinker UPnP] Discovering UPnP gateway for port %d (%s)...", port, proto))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	gw, err := discoverGateway(ctx)
	if err != nil {
		s.publish(fmt.Sprintf("[Tinker UPnP] Failed to enable UPnP: %v", err))
		return
	}

	desc := fmt.Sprintf("Tinker MC (%s)", id)
	protos := protocolsFor(proto)
	var mapped []string
	for _, p := range protos {
		if err := gw.AddPortMapping(ctx, port, p, desc); err != nil {
			s.publish(fmt.Sprintf("[Tinker UPnP] Failed to map port %d (%s): %v", port, p, err))
			if len(mapped) == 0 {
				return
			}
			continue
		}
		mapped = append(mapped, p)
	}

	cfg := loadSettings(dir, id)
	cfg.UPnPEnabled = true
	if err := saveSettings(dir, cfg); err != nil {
		s.publish(fmt.Sprintf("[Tinker UPnP] Warning: port mapped, but could not save tinker.json: %v", err))
	}

	extIP, extErr := gw.GetExternalIP(ctx)
	s.publish(fmt.Sprintf("[Tinker UPnP] Enabled! Forwarded port %d (%s) -> %s:%d", port, strings.Join(mapped, "+"), gw.localIP, port))
	if extErr == nil && extIP != "" {
		s.publish(fmt.Sprintf("[Tinker UPnP] Public address: %s:%d", extIP, port))
	} else if extErr != nil {
		s.publish(fmt.Sprintf("[Tinker UPnP] Note: could not fetch external IP: %v", extErr))
	}
}

func (m *Manager) disableUPnPForServer(id, dir string, s *server, proto string) {
	port := readPort(dir)
	s.publish(fmt.Sprintf("[Tinker UPnP] Removing UPnP port mapping for port %d...", port))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cfg := loadSettings(dir, id)
	cfg.UPnPEnabled = false
	_ = saveSettings(dir, cfg)

	gw, err := discoverGateway(ctx)
	if err != nil {
		s.publish(fmt.Sprintf("[Tinker UPnP] Disabled in settings, but could not reach gateway to remove mapping: %v", err))
		return
	}

	protos := protocolsFor(proto)
	removedAny := false
	for _, p := range protos {
		err := gw.DeletePortMapping(ctx, port, p)
		if err == nil {
			removedAny = true
		} else if !errors.Is(err, ErrMappingNotSet) {
			s.publish(fmt.Sprintf("[Tinker UPnP] Failed to remove %s mapping for port %d: %v", p, port, err))
			return
		}
	}

	if removedAny {
		s.publish(fmt.Sprintf("[Tinker UPnP] Disabled! Removed UPnP forwarding for port %d.", port))
	} else {
		s.publish(fmt.Sprintf("[Tinker UPnP] Disabled! No active UPnP mapping found for port %d.", port))
	}
}

func (m *Manager) statusUPnPForServer(id, dir string, s *server, proto string) {
	port := readPort(dir)
	cfg := loadSettings(dir, id)
	s.publish(fmt.Sprintf("[Tinker UPnP] Checking UPnP status for port %d (auto-enable on start: %v)...", port, cfg.UPnPEnabled))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	gw, err := discoverGateway(ctx)
	if err != nil {
		s.publish(fmt.Sprintf("[Tinker UPnP] Gateway unavailable: %v", err))
		return
	}

	extIP, extErr := gw.GetExternalIP(ctx)
	if extErr == nil && extIP != "" {
		s.publish(fmt.Sprintf("[Tinker UPnP] Gateway found (local IP: %s, external IP: %s)", gw.localIP, extIP))
	} else {
		s.publish(fmt.Sprintf("[Tinker UPnP] Gateway found (local IP: %s, external IP: unavailable)", gw.localIP))
	}

	for _, p := range protocolsFor(proto) {
		entry, err := gw.GetSpecificPortMappingEntry(ctx, port, p)
		if errors.Is(err, ErrMappingNotSet) {
			s.publish(fmt.Sprintf("[Tinker UPnP] Port %d (%s): NOT mapped", port, p))
			continue
		}
		if err != nil {
			s.publish(fmt.Sprintf("[Tinker UPnP] Port %d (%s): error checking mapping: %v", port, p, err))
			continue
		}
		state := "disabled"
		if entry.Enabled {
			state = "active"
		}
		s.publish(fmt.Sprintf("[Tinker UPnP] Port %d (%s): %s -> %s:%d (%s)", port, p, state, entry.InternalClient, entry.InternalPort, entry.Description))
	}
}
