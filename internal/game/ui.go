package game

import (
	"fmt"
	"math"
	"strings"

	"charm.land/lipgloss/v2"
)

// Gemeinsame Bausteine für Menüs: Rahmen, Trennstrich, Menüeintrag, Zentrierung.
// Alles reine Darstellung, keine Eingabe und kein Zustand.

const (
	emberHex = "#d28a3c"
	frameHex = "#966e46"
)

// Frame setzt body in einen Rahmen der Gesamtbreite w (inklusive Rand und Innenabstand).
func Frame(body string, w int) string {
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(frameHex)).
		Padding(0, 1).Width(w).Render(body)
}

// Rule ist ein Trennstrich mit Glut-Verlauf (in der Mitte hell, an den Enden dunkel).
func Rule(w int) string {
	var b strings.Builder
	for i := range w {
		t := 1.0
		if w > 1 {
			t = 1 - math.Abs(2*float64(i)/float64(w-1)-1)
		}
		c := fmt.Sprintf("#%02x%02x%02x", 50+int(160*t), 36+int(100*t), 24+int(36*t))
		b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Render("─"))
	}
	return b.String()
}

// MenuItem ist ein Eintrag mit Beschreibung. Der gewählte bekommt einen leuchtenden Balken.
func MenuItem(label, desc string, on bool, w int) string {
	if on {
		bar := lipgloss.NewStyle().Background(lipgloss.Color(emberHex)).Foreground(lipgloss.Color("#1a1208")).Bold(true)
		return bar.Width(w).Render(" ▶ "+label) + "\n" + dim.Render("   "+desc)
	}
	return "   " + label + "\n" + dim.Render("   "+desc)
}

// Center rückt den ganzen Block waagrecht in ein Terminal der Breite w (ohne Kürzen).
func Center(s string, w int) string {
	lines := strings.Split(s, "\n")
	widest := 0
	for _, l := range lines {
		widest = max(widest, lipgloss.Width(l))
	}
	pad := strings.Repeat(" ", max(0, (w-widest)/2))
	for i, l := range lines {
		if l != "" {
			lines[i] = pad + l
		}
	}
	return strings.Join(lines, "\n")
}
