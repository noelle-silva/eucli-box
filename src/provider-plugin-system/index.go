package providerplugin

import "strings"

type pluginIndex struct {
	records  []pluginRecord
	byID     map[string]pluginRecord
	bySource map[string]pluginRecord
}

func buildPluginIndex(records []pluginRecord) *pluginIndex {
	index := &pluginIndex{
		records:  records,
		byID:     make(map[string]pluginRecord, len(records)),
		bySource: make(map[string]pluginRecord, len(records)),
	}
	for _, record := range records {
		if record.manifest.ID != "" {
			index.byID[record.manifest.ID] = record
		}
		if record.sourceID != "" {
			index.bySource[record.sourceID] = record
		}
	}
	return index
}

func (i *pluginIndex) find(locator string) (pluginRecord, bool) {
	locator = strings.TrimSpace(locator)
	if locator == "" {
		return pluginRecord{}, false
	}
	if record, ok := i.byID[locator]; ok {
		return record, true
	}
	if record, ok := i.bySource[locator]; ok {
		return record, true
	}
	return pluginRecord{}, false
}
