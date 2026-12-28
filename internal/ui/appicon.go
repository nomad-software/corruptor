package ui

import (
	"github.com/nomad-software/qute/qtgui"

	"github.com/nomad-software/mentalist/internal/appicon"
)

var appIconCache *qtgui.QIcon

// AppIcon returns the program's icon, built once and shared by every window.
func AppIcon() *qtgui.QIcon {
	if appIconCache == nil {
		pixmap := qtgui.NewQPixmap()
		pixmap.LoadFromData(appicon.PNG)
		appIconCache = qtgui.NewQIconWithPixmap(pixmap)
	}
	return appIconCache
}
