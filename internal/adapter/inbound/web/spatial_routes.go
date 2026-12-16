package web

import "github.com/labstack/echo/v5"

// spatialRoutes registers the universe and its cards, a document's graph
// neighbourhood and the world map.
func spatialRoutes(e *echo.Echo, handler SpatialHandler, mw ...echo.MiddlewareFunc) {
	e.GET("/u", handler.FloorPage, mw...)
	e.GET(worldContentsPath, handler.WorldContents, mw...)
	e.GET("/w/:world/g/*", handler.GraphPage, mw...)
	e.GET("/w/:world/u", handler.WorldMapPage, mw...)
}
