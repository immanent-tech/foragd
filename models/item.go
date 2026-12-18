/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package models

import (
	"fmt"
	"html"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/immanent-tech/go-base/pkg/htmlx"
	"github.com/immanent-tech/go-base/pkg/markdownx"
	"github.com/immanent-tech/go-base/validation"
	feeds "github.com/immanent-tech/go-syndication"
	"github.com/immanent-tech/go-syndication/atom"
	"github.com/zeebo/xxh3"
)

// Items is a slice of [Item].
type Items []*Item

// FindByID will return the [Item] with the given [ItemID].
func (i Items) FindByID(id ItemID) *Item {
	idx := slices.IndexFunc(i, func(v *Item) bool { return v.GetID() == id })
	if idx == -1 {
		return nil
	}
	return i[idx]
}

// ExcludeIDs returns a new slice containing the [Items] which DO NOT have an id matching the given [ItemID]s.
func (i Items) ExcludeIDs(ids ...ItemID) Items {
	if len(ids) == 0 {
		return i
	}
	return slices.Collect(
		Filter(slices.Values(i), func(e *Item) bool {
			return !slices.Contains(ids, e.GetID())
		}),
	)
}

// FilterByIDs returns a new slice containing the [Items] which have an id matching the given [ItemID]s.
func (i Items) FilterByIDs(ids ...ItemID) Items {
	if len(ids) == 0 {
		return i
	}
	return slices.Collect(Filter(slices.Values(i), func(item *Item) bool {
		return slices.Contains(ids, item.GetID())
	}))
}

// FilterSince filters [Items] to ones which are newer than the given timestamp.
func (i Items) FilterSince(since time.Time) Items {
	return slices.Collect(Filter(slices.Values(i), func(item *Item) bool {
		return item.IsNewer(since)
	}))
}

// FilterByFeed filters [Items] to ones which match the given feed ID.
func (i Items) FilterByFeed(feedID FeedID) Items {
	return slices.Collect(Filter(slices.Values(i), func(v *Item) bool {
		return v.GetFeedID() == feedID
	}))
}

// GetFeedIDs retrieves a list of all [FeedID]s from all items.
func (i Items) GetFeedIDs() []FeedID {
	feedIDs := make([]FeedID, 0, len(i))
	for item := range slices.Values(i) {
		feedIDs = append(feedIDs, item.GetFeedID())
	}
	return slices.Compact(feedIDs)
}

// GetIDs retrieves a list of all [ItemID]s from all items.
func (i Items) GetIDs() []ItemID {
	itemIDs := make([]ItemID, 0, len(i))
	for item := range slices.Values(i) {
		itemIDs = append(itemIDs, item.GetID())
	}
	return slices.Compact(itemIDs)
}

// GetCategoryCounts returns a count of the occurrence of a [Category] across all
// the Items.
func (i Items) GetCategoryCounts() CategoryCounts {
	countsMap := make(map[Category]int)
	for item := range slices.Values(i) {
		for category := range slices.Values(item.GetCategories()) {
			countsMap[category]++
		}
	}
	var counts CategoryCounts
	for category, count := range maps.All(countsMap) {
		counts = append(counts, CategoryCount{Category: category, Count: count})
	}

	return counts
}

// SortByTimestamp sorts [Items] by their timestamps, in descending order (newest->oldest).
func (i Items) SortByTimestamp() Items {
	slices.SortFunc(i, func(itemA, itemB *Item) int {
		return itemA.GetTimestamp().Compare(itemB.GetTimestamp())
	})
	slices.Reverse(i)
	return i
}

// AsMap generates a map of [ItemID]->[Item] from the slice.
func (i Items) AsMap() map[ItemID]*Item {
	itemsMap := make(map[ItemID]*Item, len(i))
	for item := range slices.Values(i) {
		itemsMap[item.GetID()] = item
	}
	return itemsMap
}

// NewFeedItem generates an [Item] from the given [Feed] data.
func NewFeedItem(source *feeds.Item, feed *Feed) *Item {
	// Generate a consistent document ID from either the item ID (if it has one) or the item URL.
	var itemID ItemID
	if sourceID := source.GetID(); sourceID != "" {
		itemID = "item_" + strconv.FormatUint(xxh3.Hash([]byte(feed.GetID()+sourceID)), 10)
	} else {
		itemID = "item_" + strconv.FormatUint(xxh3.Hash([]byte(feed.GetID()+source.GetLink())), 10)
	}
	item := &Item{
		ItemID:       itemID,
		FeedID:       feed.GetID(),
		Timestamp:    time.Now().UTC(),
		Title:        source.GetTitle(),
		Description:  new(source.GetDescription()),
		SourceType:   feed.SourceType,
		URL:          source.GetLink(),
		Authors:      source.GetAuthors(),
		Contributors: source.GetContributors(),
		Copyright:    source.GetRights(),
		Categories:   source.GetCategories(),
		FeedTitle:    feed.GetTitle(),
	}

	// Add additional optional fields if present

	// If the item has a language tag, normalize and add it.
	if source.GetLanguage() != nil {
		if lang, err := NormalizeLang(*source.GetLanguage()); err != nil {
			item.Language = &lang
		}
	}

	// Comments RSS feed.
	if commentsRSS := source.GetCommentRSS(); commentsRSS != "" {
		item.CommentsRSS = &commentsRSS
	}
	// Comments URL.
	if commentsURL := source.GetCommentURL(); commentsURL != "" {
		item.CommentsURL = &commentsURL
	}
	// Geo information.
	if geo := source.GetGeoInfo(); geo != nil && !geo.IsZero() {
		item.Geo = geo
	}
	// Full content.
	if content := source.GetContent(); content != nil {
		item.Content = content
	}
	// Set the image.
	if sourceImg := source.GetImage(); sourceImg != nil {
		item.Image = NewRemoteImage(sourceImg.GetURL(), sourceImg.GetTitle())
	}

	// Add timestamps.
	sourcePublished := source.GetPublishedDate()
	sourceUpdated := source.GetUpdatedDate()
	switch {
	case sourcePublished != nil:
		// Item only has published timestamp. Set published.
		item.Published = sourcePublished.UTC()
	case sourceUpdated != nil:
		// Item only has updated timestamp. Set published = updated.
		item.Published = sourceUpdated.UTC()
		item.Updated = new(sourceUpdated.UTC())
	case !feed.GetTimestamp().IsZero():
		// Item has no published timestamp but feed has timestamp. Use feed timestamp.
		item.Published = feed.GetTimestamp()
	default:
		// Item has no published or updated timestamps. Set published = timestamp.
		item.Published = item.Timestamp
	}

	// Check for a valid published timestamp. If not valid, set the published timestamp to the feed's updated timestamp.
	if valid, _ := ValidateDatetime(item.Published); !valid {
		item.Published = feed.GetTimestamp()
	}

	// Add YouTube extension data if found.
	addYoutubeExtension(source, item)

	return item
}

// NewEmailItem generates a new [Item] from the given [Email] associated with the given [Subscription].
func NewEmailItem(email Email, subscription *Subscription) *Item {
	// Generate a consistent document ID from either the item ID (if it has one) or the item URL.
	itemID := "item_" + strconv.FormatUint(xxh3.Hash([]byte(email.GetID())), 10)
	item := &Item{
		ItemID:     itemID,
		FeedID:     subscription.GetFeedID(),
		Timestamp:  email.Timestamp(),
		Published:  email.Timestamp(),
		Updated:    new(email.Timestamp()),
		Title:      email.GetSubject(),
		SourceType: SourceTypeEmail,
		Authors:    []string{email.GetFrom().String()},
		Content:    new(email.GetBody()),
		FeedTitle:  subscription.GetTitle(),
	}

	return item
}

// addYoutubeExtension extracts and adds additional information for YouTube feeds.
func addYoutubeExtension(source *feeds.Item, item *Item) {
	if sourceNeedsYoutubeExtension(source) {
		extractYoutubeData(source, item)
	}
}

// sourceNeedsYoutubeExtension checks if a source meets all criteria for YouTube extension.
func sourceNeedsYoutubeExtension(source *feeds.Item) bool {
	if strings.Contains(source.GetLink(), "youtube.com") && strings.HasPrefix(source.GetID(), "yt:video:") {
		if entry, ok := source.ItemSource.(*atom.Entry); ok {
			return len(entry.MediaGroup.Content) > 0
		}
		return false
	}
	return false
}

// extractYoutubeData extracts YouTube metadata and populates item extension fields.
func extractYoutubeData(source *feeds.Item, item *Item) {
	entry := source.ItemSource.(*atom.Entry)
	videoID := strings.TrimPrefix(source.GetID(), "yt:video:")
	media := entry.MediaGroup.Content[0]

	item.ExtensionType = new(ItemExtensionTypeYoutube)
	item.ExtensionData = &Item_ExtensionData{}
	item.ExtensionData.FromItemExtensionYoutube(ItemExtensionYoutube{
		VideoId: videoID, Width: media.Width, Height: media.Height,
	})
}

// GetID returns the [ItemID].
func (i Item) GetID() ItemID {
	return i.ItemID
}

// GetFeedID returns the [FeedID] of the feed the item belongs to.
func (i Item) GetFeedID() FeedID {
	return i.FeedID
}

// GetLink returns the [URL] that should point to a page containing the full item content.
func (i Item) GetLink() URL {
	return i.URL
}

// GetTitle returns the item's title.
func (i Item) GetTitle() string {
	if i.Title == "" {
		return "(no title)"
	}
	return html.UnescapeString(i.Title)
}

// GetDescription returns the summary of the item content, if any.
func (i Item) GetDescription() string {
	if i.Description != nil {
		switch {
		case htmlx.IsHTML(*i.Description):
			sanitizedDesc, err := htmlx.Lint(*i.Description)
			if err != nil {
				return ""
			}
			return sanitizedDesc
		default:
			formatted, err := markdownx.ToHTML([]byte(*i.Description))
			if err != nil {
				return *i.Description
			}
			return string(formatted)
		}
	}
	return ""
}

// GetAuthors returns a slice of the item's [Author]s, if any.
func (i Item) GetAuthors() []Author {
	return generateAuthors(i.Authors)
}

// GetContributors returns a slice of the item's contributors, if any.
func (i Item) GetContributors() []Author {
	return generateAuthors(i.Contributors)
}

// GetCategories returns a slice of the item's categories, if any.
func (i Item) GetCategories() []string {
	// Just in case there are duplicate categories, avoids a validation error.
	return slices.Compact(i.Categories)
}

// GetImage returns a [RemoteImage] that can represent the item, if any.
func (i Item) GetImage() *RemoteImage {
	return i.Image
}

// GetLanguage returns the language of the item, if set.
func (i Item) GetLanguage() string {
	if i.Language != nil {
		return *i.Language
	}
	return ""
}

// GetRights returns the copyright associated with the item, if any.
func (i Item) GetRights() string {
	if i.Copyright != nil {
		return *i.Copyright
	}
	return ""
}

// GetContent returns the full item content, if set.
func (i Item) GetContent() string {
	if i.Content == nil {
		return ""
	}
	switch {
	case htmlx.IsHTML(*i.Content):
		return *i.Content
	default:
		formatted, err := markdownx.ToHTML([]byte(*i.Content))
		if err != nil {
			return *i.Content
		}
		return string(formatted)
	}
}

// HasContent returns a boolean indicating whether the item has full or partial content.
func (i Item) HasContent() bool {
	return i.Content != nil && *i.Content != ""
}

// GetTimestamp returns a timestamp indicating when the item was last updated. This will be either, the published
// timestamp, or, the updated timestamp, or the indexing timestamp, whichever is found and is a valid value, in that
// order.
func (i Item) GetTimestamp() time.Time {
	if i.Updated != nil {
		if valid, _ := ValidateDatetime(*i.Updated); valid {
			return i.Updated.UTC()
		}
	}
	if valid, _ := ValidateDatetime(i.Published); valid {
		return i.Published.UTC()
	}
	return i.Timestamp.UTC()
}

// WasUpdated returns a boolean indicating whether the item has been updated since being published.
func (i Item) WasUpdated() bool {
	if i.Updated != nil {
		upd := *i.Updated
		return !upd.IsZero()
	}
	return false
}

// IsNewer returns a boolean indicating whether this item has been updated or
// published after the given time and before now (to ignore potentially incorrect dates in the future).
func (i Item) IsNewer(since time.Time) bool {
	return i.GetTimestamp().After(since) && i.GetTimestamp().Before(time.Now().UTC())
}

// GetCommentsURL returns a URL that points to a HTML page for the item's comments, if any.
func (i Item) GetCommentsURL() URL {
	if i.CommentsURL != nil {
		return *i.CommentsURL
	}
	return ""
}

// GetCommentsRSS returns a URL that points to an RSS feed for the item's comments, if any.
func (i Item) GetCommentsRSS() URL {
	if i.CommentsRSS != nil {
		return *i.CommentsRSS
	}
	return ""
}

// Validate ensures an item is valid.
func (i Item) Validate() error {
	if err := validation.Validate.Struct(i); err != nil {
		return fmt.Errorf("item is invalid: %w", err)
	}
	return nil
}
