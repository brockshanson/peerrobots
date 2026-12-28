package mcpserver

import (
	"fmt"

	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func linkBlock(uri, name, description string) contentBlock {
	return contentBlock{Type: "resource_link", URI: uri, Name: name, Description: description, MimeType: resourceMIMEType}
}

func resultLinks(structured map[string]interface{}) []contentBlock {
	id, _ := structured["engagement_id"].(string)
	turn, _ := structured["turn"].(float64)
	var links []contentBlock
	if uri, _ := structured["retrieval_uri"].(string); uri != "" {
		links = append(links, linkBlock(uri, fmt.Sprintf("Answer %s turn %d", id, int(turn)), "This page of the answer as the peer result --json object."))
	}
	if next, ok := structured["next"].(map[string]interface{}); ok {
		if uri, _ := next["uri"].(string); uri != "" {
			links = append(links, linkBlock(uri, fmt.Sprintf("Answer %s turn %d, next page", id, int(turn)), "The rest of the answer, continuing where this page stopped."))
		}
	}
	return links
}

func panelLinks(panel map[string]interface{}) []contentBlock {
	var links []contentBlock
	voices, _ := panel["voices"].([]interface{})
	for _, raw := range voices {
		v, _ := raw.(map[string]interface{})
		result, _ := v["result"].(map[string]interface{})
		id, _ := v["engagement_id"].(string)
		turn, _ := result["turn"].(float64)
		if result == nil || !resultread.ValidID(id) || turn < 1 {
			continue
		}
		if _, has := result["response_text"].(string); !has {
			continue
		}
		index, _ := v["voice"].(float64)
		uri := resultread.ResultURI(id, int(turn), 0, resultread.DefaultPageBytes, "")
		links = append(links, linkBlock(uri, fmt.Sprintf("Panel voice %d answer (%s)", int(index), id), "This voice's answer as the peer result --json object."))
	}
	return links
}

func withLinks(res *toolResult, links []contentBlock) *toolResult {
	res.Content = append(res.Content, links...)
	return res
}
