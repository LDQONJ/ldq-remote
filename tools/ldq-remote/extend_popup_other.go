//go:build !windows

package main

import tunnel "com.ldq/ldq-tunnel"

type ExtendCascadeMenuRequest struct {
	Visible           bool                             `json:"visible"`
	ActiveCategory    string                           `json:"activeCategory"`
	ClearCategory     bool                             `json:"clearCategory,omitempty"`
	CardRightCss      float64                          `json:"cardRightCss"`
	AnchorTopCss      float64                          `json:"anchorTopCss"`
	ViewportWidthCss  float64                          `json:"viewportWidthCss"`
	ViewportHeightCss float64                          `json:"viewportHeightCss"`
	Status            *tunnel.ExtendDisplayStatusReply `json:"status,omitempty"`
}

type extendCascadeController struct{}

func startExtendCascadeController(_ *App) (*extendCascadeController, error) {
	return nil, nil
}

func (c *extendCascadeController) Sync(_ ExtendCascadeMenuRequest) {}

func (c *extendCascadeController) Hide() {}

func (c *extendCascadeController) Close() {}

func (c *extendCascadeController) RefreshTheme() {}
