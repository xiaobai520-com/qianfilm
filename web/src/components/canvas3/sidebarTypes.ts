export type CanvasSidebarPanel = 'nodes' | 'gallery' | 'library' | 'history' | 'publish'
export type CanvasSidebarMedia = { kind: 'image' | 'video' | 'audio'; label: string; url: string }
export type CanvasPublicationSlot = 'cover' | 'video'
export type CanvasPublicationFile = { url: string; name?: string }
