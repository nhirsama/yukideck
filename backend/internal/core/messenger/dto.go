package messenger

import "time"

// Capability declares a symmetric direction supported by a channel driver.
type Capability string

const (
	CapOutbound Capability = "outbound" // Can send notifications/messages out
	CapInbound  Capability = "inbound"  // Can receive incoming commands/events
)

// ConfigFieldOption describes an allowed choice for a select-type config field.
type ConfigFieldOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// ConfigField describes a driver configuration field so the frontend can render forms dynamically.
type ConfigField struct {
	Key         string              `json:"key"`
	Label       string              `json:"label"`
	Placeholder string              `json:"placeholder"`
	Secret      bool                `json:"secret"`
	Required    bool                `json:"required"`
	Type        string              `json:"type,omitempty" tstype:"'text' | 'password' | 'select' | 'textarea'"`
	Default     string              `json:"default,omitempty"`
	Options     []ConfigFieldOption `json:"options,omitempty"`
	Help        string              `json:"help,omitempty"`
	FullWidth   bool                `json:"full_width,omitempty"`
}

// DriverInfo exposes a driver's declared capabilities and config schema.
type DriverInfo struct {
	Type         string        `json:"type"`
	DisplayName  string        `json:"display_name"`
	Description  string        `json:"description"`
	Capabilities []Capability  `json:"capabilities" tstype:"('outbound' | 'inbound')[]"`
	Fields       []ConfigField `json:"fields"`
}

// Message is the platform-agnostic outbound payload.
type Message struct {
	Title   string `json:"title,omitempty"`
	Content string `json:"content"`
}

type DeliveryResult struct {
	ChannelID   int64  `json:"channel_id"`
	ChannelName string `json:"channel_name"`
	ChannelType string `json:"channel_type"`
	OK          bool   `json:"ok"`
	Error       string `json:"error,omitempty"`
}

type ChannelView struct {
	ID                int64          `json:"id"`
	Type              string         `json:"type"`
	Name              string         `json:"name"`
	Capabilities      []Capability   `json:"capabilities" tstype:"('outbound' | 'inbound')[]"`
	EnableOutbound    bool           `json:"enable_outbound"`
	EnableInbound     bool           `json:"enable_inbound"`
	IsDefaultOutbound bool           `json:"is_default_outbound"`
	Enabled           bool           `json:"enabled"`
	Config            map[string]any `json:"config" tstype:"{ [key: string]: unknown }"`
	WebhookURL        string         `json:"webhook_url,omitempty"`
	WebhookWarning    string         `json:"webhook_warning,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

// PushFormatInfo describes a push endpoint compatibility protocol so the frontend can render options dynamically.
type PushFormatInfo struct {
	Key         string `json:"key"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	ExampleJSON string `json:"example_json"`
	SupportsGET bool   `json:"supports_get"`
}

type PushEndpointView struct {
	ID               int64      `json:"id"`
	Name             string     `json:"name"`
	Slug             string     `json:"slug"`
	PushURL          string     `json:"push_url"`
	PayloadFormat    string     `json:"payload_format"`
	TargetMode       string     `json:"target_mode" tstype:"'default' | 'selected'"`
	TargetChannelIDs []int64    `json:"target_channel_ids"`
	Enabled          bool       `json:"enabled"`
	LastCalledAt     *time.Time `json:"last_called_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

type UpsertChannelInput struct {
	Type              string         `json:"type"`
	Name              string         `json:"name"`
	EnableOutbound    bool           `json:"enable_outbound"`
	EnableInbound     bool           `json:"enable_inbound"`
	IsDefaultOutbound bool           `json:"is_default_outbound"`
	Enabled           bool           `json:"enabled"`
	Config            map[string]any `json:"config" tstype:"{ [key: string]: unknown }"`
}

type UpsertPushEndpointInput struct {
	Name             string  `json:"name"`
	Slug             string  `json:"slug"`
	PayloadFormat    string  `json:"payload_format,omitempty"`
	TargetMode       string  `json:"target_mode" tstype:"'default' | 'selected'"`
	TargetChannelIDs []int64 `json:"target_channel_ids"`
	Enabled          bool    `json:"enabled"`
}

type InboundSettingsView struct {
	DefaultTextModule  string     `json:"default_text_module"`
	DefaultMediaModule string     `json:"default_media_module"`
	UpdatedAt          *time.Time `json:"updated_at,omitempty"`
}

type UpdateInboundSettingsInput struct {
	DefaultTextModule  string `json:"default_text_module"`
	DefaultMediaModule string `json:"default_media_module"`
}

type CommandInfo struct {
	Command     string `json:"command"`
	Usage       string `json:"usage"`
	Description string `json:"description"`
	ModuleID    string `json:"module_id"`
	ModuleName  string `json:"module_name"`
}

type TextCandidateInfo struct {
	ModuleID    string `json:"module_id"`
	ModuleName  string `json:"module_name"`
	Description string `json:"description"`
}

type MediaCandidateInfo struct {
	ModuleID    string   `json:"module_id"`
	ModuleName  string   `json:"module_name"`
	MediaTypes  []string `json:"media_types"`
	Description string   `json:"description"`
}

type InboundSettingsResponse struct {
	Settings        InboundSettingsView  `json:"settings"`
	TextCandidates  []TextCandidateInfo  `json:"text_candidates"`
	MediaCandidates []MediaCandidateInfo `json:"media_candidates"`
	Commands        []CommandInfo        `json:"commands"`
}
