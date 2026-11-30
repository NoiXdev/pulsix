package rolloutweb

import (
	"sort"
	"strconv"
	"strings"
)

// lang is a page language: en or de (plan R9).
type lang string

const (
	langEN lang = "en"
	langDE lang = "de"
)

// pickLang chooses the page language from an Accept-Language header: the
// supported language with the highest quality, English when none is
// named or the header cannot be read.
func pickLang(header string) lang {
	type cand struct {
		l lang
		q float64
		i int
	}
	var cands []cand
	for i, part := range strings.Split(header, ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				continue
			}
			q = f
		}
		if q <= 0 {
			continue
		}
		primary, _, _ := strings.Cut(strings.ToLower(tag), "-")
		switch primary {
		case "de":
			cands = append(cands, cand{langDE, q, i})
		case "en":
			cands = append(cands, cand{langEN, q, i})
		}
	}
	if len(cands) == 0 {
		return langEN
	}
	sort.SliceStable(cands, func(a, b int) bool { return cands[a].q > cands[b].q })
	return cands[0].l
}

// texts are a page's strings in one language. The public page never
// names the technology behind it, only the product and the steps.
type texts struct {
	Lang               string
	InvalidTitle       string
	InvalidBody        string
	TooManyTitle       string
	TooManyBody        string
	Title              string // "Connect this device to %s"
	Intro              string
	Step1              string
	AdminRights        string
	MacDownload        string
	MacNote            string
	MacTitle           string
	MacUnavailable     string
	WindowsTitle       string
	WindowsUnavailable string
	OtherSystems       string
	LinuxNote          string
	Step2              string
	Step2Body          string
	ConnectButton      string
	ConnectTitle       string
	OpenAgent          string
	OpenAgentBody      string
	FallbackTitle      string
	FallbackBody       string
	Copy               string
	Copied             string
	CodeValid          string
	Confirm            string
	Back               string
}

var catalogue = map[lang]texts{
	langEN: {
		Lang:               "en",
		InvalidTitle:       "This link is not valid",
		InvalidBody:        "It may have expired or been withdrawn. Ask the person who sent it to you for a new one.",
		TooManyTitle:       "Too many requests",
		TooManyBody:        "Please wait a minute and try again.",
		Title:              "Connect this device to %s",
		Intro:              "Two steps connect this computer: install the agent, then connect it.",
		Step1:              "1. Install the agent",
		AdminRights:        "You need administrator rights on this computer to install it.",
		MacDownload:        "Download for Mac",
		MacNote:            "One installer for Apple silicon and Intel Macs.",
		MacTitle:           "macOS",
		MacUnavailable:     "The installer for Mac is not available yet.",
		WindowsTitle:       "Windows",
		WindowsUnavailable: "The installer for Windows is not available yet.",
		OtherSystems:       "Other systems",
		LinuxNote:          "Linux computers are connected with the install command your administrator has.",
		Step2:              "2. Connect",
		Step2Body:          "Once the agent is installed, connect this computer. The agent asks you to confirm before it connects.",
		ConnectButton:      "Connect this device",
		ConnectTitle:       "Connect this device to %s",
		OpenAgent:          "Open the agent",
		OpenAgentBody:      "Your browser asks whether it may open Pulsix Agent. Allow it, then confirm on the page that opens.",
		FallbackTitle:      "Nothing happened?",
		FallbackBody:       "Copy this connect string. Then open the Pulsix Agent app in the Applications folder of this computer and paste the string into the page it opens.",
		Copy:               "Copy",
		Copied:             "Copied",
		CodeValid:          "This connection is valid for 10 minutes and works once. If it expires, start again.",
		Confirm:            "That page shows the name above and asks you to confirm. Nothing connects without your yes.",
		Back:               "Start again",
	},
	langDE: {
		Lang:               "de",
		InvalidTitle:       "Dieser Link ist nicht gültig",
		InvalidBody:        "Er ist vielleicht abgelaufen oder wurde zurückgezogen. Bitte die Person, die ihn dir geschickt hat, um einen neuen.",
		TooManyTitle:       "Zu viele Anfragen",
		TooManyBody:        "Bitte warte eine Minute und versuche es dann erneut.",
		Title:              "Dieses Gerät mit %s verbinden",
		Intro:              "Zwei Schritte verbinden diesen Computer: Agent installieren, dann verbinden.",
		Step1:              "1. Agent installieren",
		AdminRights:        "Für die Installation brauchst du Administratorrechte auf diesem Computer.",
		MacDownload:        "Für Mac herunterladen",
		MacNote:            "Ein Installationsprogramm für Macs mit Apple Silicon und Intel.",
		MacTitle:           "macOS",
		MacUnavailable:     "Das Installationsprogramm für Mac ist noch nicht verfügbar.",
		WindowsTitle:       "Windows",
		WindowsUnavailable: "Das Installationsprogramm für Windows ist noch nicht verfügbar.",
		OtherSystems:       "Andere Systeme",
		LinuxNote:          "Linux-Computer werden mit dem Installationsbefehl verbunden, den deine Administration hat.",
		Step2:              "2. Verbinden",
		Step2Body:          "Sobald der Agent installiert ist, verbinde diesen Computer. Der Agent fragt dich, bevor er sich verbindet.",
		ConnectButton:      "Dieses Gerät verbinden",
		ConnectTitle:       "Dieses Gerät mit %s verbinden",
		OpenAgent:          "Agent öffnen",
		OpenAgentBody:      "Dein Browser fragt, ob er Pulsix Agent öffnen darf. Erlaube es und bestätige dann auf der Seite, die sich öffnet.",
		FallbackTitle:      "Nichts passiert?",
		FallbackBody:       "Kopiere diese Verbindungszeichenfolge. Öffne dann die App „Pulsix Agent“ im Ordner „Programme“ dieses Computers und füge sie auf der Seite ein, die sich öffnet.",
		Copy:               "Kopieren",
		Copied:             "Kopiert",
		CodeValid:          "Diese Verbindung gilt 10 Minuten und funktioniert einmal. Ist sie abgelaufen, fang neu an.",
		Confirm:            "Diese Seite zeigt den Namen oben an und fragt dich. Ohne dein Ja wird nichts verbunden.",
		Back:               "Neu anfangen",
	},
}
