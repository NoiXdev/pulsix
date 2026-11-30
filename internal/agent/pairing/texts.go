package pairing

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// texts are the pairing page's strings in one language. Public texts:
// they never name the technology behind the product.
type texts struct {
	Lang          string
	Title         string
	PasteBody     string
	PasteLabel    string
	Continue      string
	InvalidLink   string
	QuestionPre   string // "Connect this device to "
	QuestionMid   string // " at "
	QuestionPost  string // "?"
	ProbingLine   string
	AgentDetail   string
	Connect       string
	Cancel        string
	NothingYet    string
	Checking      string
	Connecting    string
	SelfRefresh   string
	ConnectedPre  string
	ConnectedPost string
	FailedTitle   string
	UnusableTitle string
	Cancelled     string
	Expired       string
	Enrolled      string
	StartAgain    string
	WhyRefused    string
	WhyMismatch   string
	WhyBusy       string
	WhyUnreached  string
	WhyEnrol      string
	WhyAgentPort  string
	WhyCertName   string
	WhyOther      string
	Forbidden     string
	NoAccess      string
	Used          string
	PreviousPre   string
	ElsewherePre  string
	ElsewhereMid  string
	ElsewherePost string
	AnotherOrg    string
	PreviousPost  string
}

var english = texts{
	Lang:          "en",
	Title:         "Connect this device",
	PasteBody:     "Paste the connect string from the connection page.",
	PasteLabel:    "Connect string",
	Continue:      "Continue",
	InvalidLink:   "This is not a valid connect string. Copy it again from the connection page.",
	QuestionPre:   "Connect this device to ",
	QuestionMid:   " at ",
	QuestionPost:  "?",
	ProbingLine:   "This device will also check other hosts on your network.",
	AgentDetail:   "The device connects to ",
	Connect:       "Connect",
	Cancel:        "Cancel",
	NothingYet:    "Nothing is connected until you choose Connect.",
	Checking:      "Checking the connection…",
	Connecting:    "Connecting…",
	SelfRefresh:   "This page updates itself.",
	ConnectedPre:  "This device is connected to ",
	ConnectedPost: ".",
	FailedTitle:   "Connecting failed",
	UnusableTitle: "This connection cannot be used",
	Cancelled:     "Cancelled. Nothing was connected.",
	Expired:       "This request has expired. Open the connection page again.",
	Enrolled:      "This device is already connected. It cannot be connected to another organization.",
	StartAgain:    "Start again",
	WhyRefused:    "The connection was refused. It may have expired or been used already. Start again from the connection page.",
	WhyMismatch:   "The answer did not come from the organization the link names. Nothing was connected.",
	WhyBusy:       "Too many attempts. Wait a minute and try again.",
	WhyUnreached:  "The server could not be reached. Check the network and try again.",
	WhyEnrol:      "The server refused to connect this device. Start again from the connection page.",
	WhyAgentPort:  "This device could not reach the server's agent connection. Ask your administrator to check that it is reachable from this network, then start again from the connection page.",
	WhyCertName:   "The server's certificate does not match its agent address. Ask your administrator to check the server's settings, then start again from the connection page.",
	WhyOther:      "Something went wrong. Start again from the connection page.",
	Forbidden:     "This page is only available on this device.",
	ElsewherePre:  "This device belongs to ",
	ElsewhereMid:  ". To connect it elsewhere, an administrator on this Mac runs ",
	ElsewherePost: ".",
	AnotherOrg:    "another organization",
	PreviousPre:   "This device was connected to ",
	PreviousPost:  " before. That connection has expired; it can be connected to it again.",
	Used:          "This page was already used. To connect this device, open the Pulsix Agent app again.",
	NoAccess:      "To connect this device, open the Pulsix Agent app in your Applications folder, or choose Connect this device on the connection page again. The app opens this page for the person logged in at this device.",
}

var german = texts{
	Lang:          "de",
	Title:         "Dieses Gerät verbinden",
	PasteBody:     "Füge die Verbindungszeichenfolge von der Verbindungsseite ein.",
	PasteLabel:    "Verbindungszeichenfolge",
	Continue:      "Weiter",
	InvalidLink:   "Das ist keine gültige Verbindungszeichenfolge. Kopiere sie erneut von der Verbindungsseite.",
	QuestionPre:   "Dieses Gerät mit ",
	QuestionMid:   " auf ",
	QuestionPost:  " verbinden?",
	ProbingLine:   "Dieses Gerät prüft außerdem andere Hosts in deinem Netzwerk.",
	AgentDetail:   "Das Gerät verbindet sich mit ",
	Connect:       "Verbinden",
	Cancel:        "Abbrechen",
	NothingYet:    "Erst mit „Verbinden“ wird etwas verbunden.",
	Checking:      "Prüfe die Verbindung …",
	Connecting:    "Verbinde …",
	SelfRefresh:   "Diese Seite aktualisiert sich selbst.",
	ConnectedPre:  "Dieses Gerät ist mit ",
	ConnectedPost: " verbunden.",
	FailedTitle:   "Verbinden fehlgeschlagen",
	UnusableTitle: "Diese Verbindung kann nicht genutzt werden",
	Cancelled:     "Abgebrochen. Es wurde nichts verbunden.",
	Expired:       "Diese Anfrage ist abgelaufen. Öffne die Verbindungsseite erneut.",
	Enrolled:      "Dieses Gerät ist bereits verbunden. Es kann nicht mit einer anderen Organisation verbunden werden.",
	StartAgain:    "Neu anfangen",
	WhyRefused:    "Die Verbindung wurde abgelehnt. Vielleicht ist sie abgelaufen oder wurde schon benutzt. Fang auf der Verbindungsseite neu an.",
	WhyMismatch:   "Die Antwort kam nicht von der Organisation, die der Link nennt. Es wurde nichts verbunden.",
	WhyBusy:       "Zu viele Versuche. Warte eine Minute und versuche es dann erneut.",
	WhyUnreached:  "Der Server war nicht erreichbar. Prüfe das Netzwerk und versuche es erneut.",
	WhyEnrol:      "Der Server hat das Verbinden dieses Geräts abgelehnt. Fang auf der Verbindungsseite neu an.",
	WhyAgentPort:  "Dieses Gerät hat die Agent-Verbindung des Servers nicht erreicht. Bitte deine Administration zu prüfen, ob sie aus diesem Netzwerk erreichbar ist, und fang dann auf der Verbindungsseite neu an.",
	WhyCertName:   "Das Zertifikat des Servers passt nicht zu seiner Agent-Adresse. Bitte deine Administration, die Einstellungen des Servers zu prüfen, und fang dann auf der Verbindungsseite neu an.",
	WhyOther:      "Etwas ist schiefgegangen. Fang auf der Verbindungsseite neu an.",
	Forbidden:     "Diese Seite ist nur auf diesem Gerät erreichbar.",
	ElsewherePre:  "Dieses Gerät gehört zu ",
	ElsewhereMid:  ". Um es anderswo zu verbinden, führt jemand mit Administratorrechten auf diesem Mac ",
	ElsewherePost: " aus.",
	AnotherOrg:    "einer anderen Organisation",
	PreviousPre:   "Dieses Gerät war zuvor mit ",
	PreviousPost:  " verbunden. Diese Verbindung ist abgelaufen; das Gerät kann erneut damit verbunden werden.",
	Used:          "Diese Seite wurde bereits verwendet. Um dieses Gerät zu verbinden, öffne die App „Pulsix Agent“ erneut.",
	NoAccess:      "Um dieses Gerät zu verbinden, öffne die App „Pulsix Agent“ im Ordner „Programme“ oder wähle auf der Verbindungsseite erneut „Dieses Gerät verbinden“. Die App öffnet diese Seite für die Person, die an diesem Gerät angemeldet ist.",
}

// textsFor picks the page language from Accept-Language: German when it
// is preferred over English, English otherwise.
func textsFor(r *http.Request) texts {
	type pref struct {
		lang string
		q    float64
	}
	var prefs []pref
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				continue
			}
			q = f
		}
		base, _, _ := strings.Cut(strings.ToLower(tag), "-")
		if (base == "de" || base == "en") && q > 0 {
			prefs = append(prefs, pref{base, q})
		}
	}
	sort.SliceStable(prefs, func(a, b int) bool { return prefs[a].q > prefs[b].q })
	if len(prefs) > 0 && prefs[0].lang == "de" {
		return german
	}
	return english
}

// why is the page's sentence for a failure.
func (t texts) why(err error) string {
	switch {
	case errors.Is(err, ErrRefused):
		return t.WhyRefused
	case errors.Is(err, ErrMismatch):
		return t.WhyMismatch
	case errors.Is(err, ErrBusy):
		return t.WhyBusy
	case errors.Is(err, ErrUnreachable):
		return t.WhyUnreached
	case errors.Is(err, ErrEnrolFailed):
		return t.WhyEnrol
	case errors.Is(err, ErrAgentUnreachable):
		return t.WhyAgentPort
	case errors.Is(err, ErrCertName):
		return t.WhyCertName
	}
	return t.WhyOther
}
