package websearch

import (
	"fmt"
	"strings"
)

func formatContent(response searchResponse, request searchRequest) (string, bool) {
	var builder strings.Builder
	builder.WriteString("## Web Search Results\n\n")
	fmt.Fprintf(&builder, "Provider: `%s`  \n", response.Provider)
	if searchType, ok := response.Metadata["searchType"].(string); ok && strings.TrimSpace(searchType) != "" {
		fmt.Fprintf(&builder, "Search Type: `%s`  \n", strings.TrimSpace(searchType))
	}
	fmt.Fprintf(&builder, "Query: `%s`\n\n", response.Query)
	if strings.TrimSpace(response.Answer) != "" {
		builder.WriteString("### Answer\n\n")
		builder.WriteString(strings.TrimSpace(response.Answer))
		builder.WriteString("\n\n")
	}
	if len(response.Results) == 0 {
		builder.WriteString("No search results returned.\n")
		return truncateWithState(builder.String(), request.MaxOutputChars)
	}
	builder.WriteString("### Results\n\n")
	for index, result := range response.Results {
		title := firstNonEmpty(result.Title, result.URL, "Untitled")
		if result.URL != "" {
			fmt.Fprintf(&builder, "%d. [%s](%s)\n", index+1, escapeMarkdownLinkText(title), result.URL)
		} else {
			fmt.Fprintf(&builder, "%d. %s\n", index+1, title)
		}
		if result.Score != nil {
			fmt.Fprintf(&builder, "   Score: %.4f\n", *result.Score)
		}
		if strings.TrimSpace(result.Author) != "" {
			fmt.Fprintf(&builder, "   Author: %s\n", strings.TrimSpace(result.Author))
		}
		if result.HasEngagement {
			fmt.Fprintf(&builder, "   Votes/Comments: %d / %d\n", result.VoteUpCount, result.CommentCount)
		}
		if strings.TrimSpace(result.EditTime) != "" {
			fmt.Fprintf(&builder, "   Edit time: %s\n", strings.TrimSpace(result.EditTime))
		}
		if strings.TrimSpace(result.Snippet) != "" {
			builder.WriteString("   ")
			builder.WriteString(strings.TrimSpace(result.Snippet))
			builder.WriteString("\n")
		}
		if request.IncludeContent && strings.TrimSpace(result.Content) != "" && strings.TrimSpace(result.Content) != strings.TrimSpace(result.Snippet) {
			builder.WriteString("\n")
			builder.WriteString(indent(strings.TrimSpace(result.Content), "   "))
			builder.WriteString("\n")
		}
		builder.WriteString("\n")
	}
	return truncateWithState(builder.String(), request.MaxOutputChars)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func truncateWithState(text string, limit int) (string, bool) {
	if limit <= 0 {
		return text, false
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text, false
	}
	return string(runes[:limit]), true
}

func truncateText(text string, limit int) string {
	truncated, _ := truncateWithState(text, limit)
	return truncated
}

func escapeMarkdownLinkText(text string) string {
	return strings.ReplaceAll(text, "]", "\\]")
}

func indent(text string, prefix string) string {
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		lines[index] = prefix + line
	}
	return strings.Join(lines, "\n")
}
