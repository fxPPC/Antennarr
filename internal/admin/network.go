package admin

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"

	"antennarr/internal/config"
)

type networkSettings struct {
	TunerURL  string `json:"tuner_url"`
	PortRange string `json:"port_range"`
}

type networkView struct {
	Saved        networkSettings `json:"saved"`
	ActiveURL    string          `json:"active_url"`
	NextURL      string          `json:"next_url"`
	ManagedPorts bool            `json:"managed_ports"`
	Pending      bool            `json:"pending"`
}

func (a *API) resolveNetwork(c config.Config) (networkView, config.Listeners, error) {
	managed, err := config.PortRangeManaged(a.DataRoot)
	if err != nil {
		return networkView{}, config.Listeners{}, err
	}
	next, err := config.ResolveListeners(a.DataRoot, c.PortRange, a.Desktop)
	if err != nil {
		return networkView{}, next, err
	}
	override := c.TunerBaseURL
	if override == "" {
		override = os.Getenv("ANTENNARR_BASE_URL")
	}
	url, err := next.BaseURL(override, a.Desktop)
	if err != nil {
		return networkView{}, next, err
	}
	return networkView{
		Saved:     networkSettings{TunerURL: c.TunerBaseURL, PortRange: next.Range},
		ActiveURL: a.BaseURL, NextURL: url, ManagedPorts: managed || a.PortRange == "",
		Pending: url != a.BaseURL || next.Range != a.PortRange,
	}, next, nil
}

func (a *API) networkSettings(w http.ResponseWriter, _ *http.Request) {
	c, err := config.Load(a.DataRoot)
	if err == nil {
		var view networkView
		view, _, err = a.resolveNetwork(c)
		if err == nil {
			response(w, view)
			return
		}
	}
	failure(w, http.StatusInternalServerError, "Network settings unavailable")
}

func (a *API) saveNetworkSettings(w http.ResponseWriter, r *http.Request) {
	var patch struct {
		TunerURL  *string `json:"tuner_url"`
		PortRange *string `json:"port_range"`
	}
	if !decode(w, r, &patch) {
		return
	}
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	c, err := config.Load(a.DataRoot)
	if err != nil {
		failure(w, http.StatusInternalServerError, "Network settings unavailable")
		return
	}
	if patch.TunerURL != nil {
		c.TunerBaseURL = strings.TrimSpace(*patch.TunerURL)
		if c.TunerBaseURL != "" {
			if err := config.ValidateTunerBaseURL(c.TunerBaseURL); err != nil {
				failure(w, http.StatusBadRequest, err.Error())
				return
			}
		}
	}
	if patch.PortRange != nil {
		managed, err := config.PortRangeManaged(a.DataRoot)
		if err != nil {
			failure(w, http.StatusInternalServerError, "Network settings unavailable")
			return
		}
		// Moving a legacy layout can shrink its port pool and strand saved tuners.
		if managed || a.PortRange == "" {
			failure(w, http.StatusConflict, "Change these listener ports in your deployment or installer")
			return
		}
		c.PortRange = strings.TrimSpace(*patch.PortRange)
		if c.PortRange == "" {
			failure(w, http.StatusBadRequest, "Enter a range of seven consecutive TCP ports")
			return
		}
	}
	view, next, err := a.resolveNetwork(c)
	if err != nil {
		failure(w, http.StatusBadRequest, err.Error())
		return
	}
	if patch.PortRange != nil && next.Range != a.PortRange {
		if err := a.checkNewPorts(next); err != nil {
			failure(w, http.StatusConflict, err.Error())
			return
		}
	}
	if err := config.Save(a.DataRoot, c); err != nil {
		failure(w, http.StatusInternalServerError, "Could not save network settings")
		return
	}
	response(w, view)
}

// Test new ports before staging them. Existing listeners will be released on restart.
func (a *API) checkNewPorts(next config.Listeners) error {
	current := make(map[string]bool)
	for _, address := range []string{a.PrimaryListen, a.AdminListen} {
		_, port, _ := net.SplitHostPort(address)
		current[port] = true
	}
	for port := a.ports().First; port <= a.ports().Last; port++ {
		current[strconv.Itoa(port)] = true
	}
	addresses := []string{next.Primary, next.Admin}
	host, _, _ := net.SplitHostPort(next.Primary)
	for port := next.Extra.First; port <= next.Extra.Last; port++ {
		addresses = append(addresses, net.JoinHostPort(host, strconv.Itoa(port)))
	}
	for _, address := range addresses {
		_, port, _ := net.SplitHostPort(address)
		if current[port] {
			continue
		}
		listener, err := net.Listen("tcp", address)
		if err != nil {
			return fmt.Errorf("TCP port %s is unavailable. Choose another range", port)
		}
		listener.Close()
	}
	return nil
}
