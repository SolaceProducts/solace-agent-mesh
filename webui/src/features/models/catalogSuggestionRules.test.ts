// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { applyPricing, asOfDataDate, decidePricing, decidePricingSuggestion, decideTokens, pricingFormFromCatalog, shownPricingState, shownTokensState, type SuggestionState } from "./catalogSuggestionRules";
import { EMPTY_PRICING_FORM, type PricingFormValues } from "./modelPricing";

const catalogWithCache = { input: "3", output: "15", cacheRead: "0.3", cacheWrite: "3.75" };
const catalogWithoutCache = { input: "2.5", output: "10", cacheRead: null, cacheWrite: null };

const filledWithCache: PricingFormValues = { input: "3.00", output: "15.00", cacheRead: "0.30", cacheWrite: "3.75", breakOutCacheRates: true };
const filledWithoutCache: PricingFormValues = { input: "2.50", output: "10.00", cacheRead: "", cacheWrite: "", breakOutCacheRates: false };
const handCacheRates: PricingFormValues = { input: "2.50", output: "10.00", cacheRead: "1.25", cacheWrite: "2.50", breakOutCacheRates: true };
const empty: PricingFormValues = { input: "", output: "", cacheRead: "", cacheWrite: "", breakOutCacheRates: false };

describe("pricingFormFromCatalog", () => {
    test.each([
        { name: "both cache rates break out the cache when the form offers it", pricing: catalogWithCache, offersCacheRates: true, want: filledWithCache },
        { name: "cache rates are dropped when the form offers none", pricing: catalogWithCache, offersCacheRates: false, want: { input: "3.00", output: "15.00", cacheRead: "", cacheWrite: "", breakOutCacheRates: false } },
        { name: "no cache rates leave the cache unbroken", pricing: catalogWithoutCache, offersCacheRates: true, want: filledWithoutCache },
    ])("$name", ({ pricing, offersCacheRates, want }) => {
        expect(pricingFormFromCatalog(pricing, offersCacheRates)).toEqual(want);
    });
});

describe("decidePricingSuggestion", () => {
    test.each([
        { name: "fields still holding the last fill are filled again", current: { ...filledWithCache, input: "3.00" }, catalog: filledWithCache, lastFilled: filledWithCache, want: "filled" },
        { name: "fields equal to the catalog need nothing", current: { ...filledWithCache, input: "3", cacheRead: "0.3" }, catalog: filledWithCache, lastFilled: null, want: "none" },
        { name: "fields that differ in a rate are offered the catalog", current: { ...filledWithCache, input: "1.00" }, catalog: filledWithCache, lastFilled: null, want: "offered" },
        { name: "fields that differ only in the cache break-out are offered the catalog", current: { ...filledWithCache, breakOutCacheRates: false }, catalog: filledWithCache, lastFilled: null, want: "offered" },
        { name: "fields edited since the last fill are offered the catalog", current: { ...filledWithCache, output: "20.00" }, catalog: filledWithCache, lastFilled: filledWithCache, want: "offered" },
        { name: "cache rates entered by hand need nothing when the catalog lists none", current: handCacheRates, catalog: filledWithoutCache, lastFilled: null, want: "none" },
        { name: "cache rates added by hand since a fill without them are kept, not filled again", current: handCacheRates, catalog: filledWithoutCache, lastFilled: filledWithoutCache, want: "none" },
    ])("$name", ({ current, catalog, lastFilled, want }) => {
        expect(decidePricingSuggestion(current, catalog, lastFilled)).toBe(want);
    });
});

describe("applyPricing", () => {
    test.each([
        { name: "a catalog with cache rates replaces the whole form", current: handCacheRates, catalog: filledWithCache, want: filledWithCache },
        { name: "a catalog with cache rates breaks them out on a form that had none", current: { ...filledWithoutCache, input: "9.00" }, catalog: filledWithCache, want: filledWithCache },
        { name: "a catalog without cache rates keeps the cache rates entered by hand", current: { ...handCacheRates, input: "9.00" }, catalog: filledWithoutCache, want: handCacheRates },
    ])("$name", ({ current, catalog, want }) => {
        expect(applyPricing(current, catalog)).toEqual({ state: "none", lastFilled: want, write: want });
    });
});

describe("decidePricing", () => {
    test.each([
        { name: "an empty form is offered the catalog and not written", current: empty, catalog: filledWithCache, lastFilled: null, want: { state: "offered", lastFilled: null, write: null } },
        { name: "an empty form is filled when the model changed", current: empty, catalog: filledWithCache, lastFilled: null, modelChanged: true, want: { state: "filled", lastFilled: filledWithCache, write: filledWithCache } },
        { name: "a form already holding the fill is not written again", current: { ...filledWithCache, input: "3" }, catalog: filledWithCache, lastFilled: filledWithCache, want: { state: "filled", lastFilled: filledWithCache, write: null } },
        { name: "a changed model replaces rates entered by hand", current: handCacheRates, catalog: filledWithoutCache, lastFilled: null, modelChanged: true, want: { state: "filled", lastFilled: filledWithoutCache, write: filledWithoutCache } },
        { name: "no catalog entry clears a form still holding the last fill", current: filledWithCache, catalog: null, lastFilled: filledWithCache, want: { state: "none", lastFilled: null, write: EMPTY_PRICING_FORM } },
        { name: "no catalog entry leaves an edited form alone", current: handCacheRates, catalog: null, lastFilled: filledWithCache, want: { state: "none", lastFilled: filledWithCache, write: null } },
    ] satisfies { name: string; current: PricingFormValues; catalog: PricingFormValues | null; lastFilled: PricingFormValues | null; modelChanged?: boolean; want: unknown }[])("$name", ({ current, catalog, lastFilled, modelChanged, want }) => {
        expect(decidePricing(current, catalog, lastFilled, modelChanged)).toEqual(want);
    });
});

describe("decideTokens", () => {
    test.each([
        { name: "a blank field is filled from the catalog", current: "", catalog: 200000, lastFilled: null, want: { state: "filled", lastFilled: 200000, write: "200000" } },
        { name: "a field already holding the fill is not written again", current: "200000", catalog: 200000, lastFilled: 200000, want: { state: "filled", lastFilled: 200000, write: null } },
        { name: "a field that differs from the catalog is left alone", current: "100000", catalog: 200000, lastFilled: null, want: { state: "none", lastFilled: null, write: null } },
        { name: "a field edited since the last fill is left alone", current: "100000", catalog: 200000, lastFilled: 128000, want: { state: "none", lastFilled: 128000, write: null } },
        { name: "a field still holding the last fill takes the next model's limit", current: "128000", catalog: 200000, lastFilled: 128000, want: { state: "filled", lastFilled: 200000, write: "200000" } },
        { name: "text that is not a count is filled", current: "lots", catalog: 200000, lastFilled: null, want: { state: "filled", lastFilled: 200000, write: "200000" } },
        { name: "a changed model replaces a limit entered by hand", current: "100000", catalog: 200000, lastFilled: null, modelChanged: true, want: { state: "filled", lastFilled: 200000, write: "200000" } },
        { name: "a changed model whose limit the catalog does not list keeps a limit entered by hand", current: "100000", catalog: null, lastFilled: null, modelChanged: true, want: { state: "none", lastFilled: null, write: null } },
        { name: "no catalog limit clears a field still holding the last fill", current: "128000", catalog: null, lastFilled: 128000, want: { state: "none", lastFilled: null, write: "" } },
        { name: "no catalog limit leaves an edited field alone", current: "100000", catalog: null, lastFilled: 128000, want: { state: "none", lastFilled: 128000, write: null } },
    ] satisfies { name: string; current: string; catalog: number | null; lastFilled: number | null; modelChanged?: boolean; want: unknown }[])("$name", ({ current, catalog, lastFilled, modelChanged, want }) => {
        expect(decideTokens(current, catalog, lastFilled, modelChanged)).toEqual(want);
    });
});

describe("shownPricingState", () => {
    const filled = { state: "filled", lastFilled: filledWithCache, write: filledWithCache } as const;
    const applied = { state: "none", lastFilled: filledWithCache, write: filledWithCache } as const;
    const savedAsListed = { state: "none", lastFilled: null, write: null } as const;
    const offered = { state: "offered", lastFilled: null, write: null } as const;
    test.each([
        { name: "fields still holding the fill say they were filled", decided: filled, current: { ...filledWithCache, input: "3" }, catalog: filledWithCache, want: "filled" },
        { name: "a filled price edited since is offered the catalog", decided: filled, current: { ...filledWithCache, input: "9.00" }, catalog: filledWithCache, want: "offered" },
        { name: "cache rates added by hand to a fill without them show nothing", decided: { state: "filled", lastFilled: filledWithoutCache, write: null }, current: handCacheRates, catalog: filledWithoutCache, want: "none" },
        { name: "applied prices show nothing", decided: applied, current: filledWithCache, catalog: filledWithCache, want: "none" },
        { name: "applied prices edited since are offered the catalog", decided: applied, current: { ...filledWithCache, output: "20.00" }, catalog: filledWithCache, want: "offered" },
        { name: "saved prices equal to the catalog and edited since are offered it", decided: savedAsListed, current: { ...filledWithCache, input: "1.00" }, catalog: filledWithCache, want: "offered" },
        { name: "offered prices typed in by hand show nothing", decided: offered, current: filledWithCache, catalog: filledWithCache, want: "none" },
        { name: "an empty form stays offered", decided: offered, current: undefined, catalog: filledWithCache, want: "offered" },
        { name: "no catalog prices show nothing whatever the form holds", decided: savedAsListed, current: handCacheRates, catalog: null, want: "none" },
    ] satisfies { name: string; decided: Parameters<typeof shownPricingState>[0]; current: PricingFormValues | undefined; catalog: PricingFormValues | null; want: SuggestionState }[])("$name", ({ decided, current, catalog, want }) => {
        expect(shownPricingState(decided, current, catalog)).toBe(want);
    });
});

describe("shownTokensState", () => {
    test.each([
        { name: "a field still holding the fill says it was filled", decided: { state: "filled", lastFilled: 200000, write: "200000" }, current: "200000", want: "filled" },
        { name: "a filled field edited since says nothing", decided: { state: "filled", lastFilled: 200000, write: "200000" }, current: "100000", want: "none" },
        { name: "a filled field cleared since says nothing", decided: { state: "filled", lastFilled: 200000, write: null }, current: "", want: "none" },
        { name: "a field that was never filled says nothing", decided: { state: "none", lastFilled: 200000, write: null }, current: "200000", want: "none" },
    ] satisfies { name: string; decided: Parameters<typeof shownTokensState>[0]; current: string; want: string }[])("$name", ({ decided, current, want }) => {
        expect(shownTokensState(decided, current)).toBe(want);
    });
});

describe("asOfDataDate", () => {
    test.each([
        { name: "the day the data was collected, in UTC", dataAsOf: "2026-11-20T23:59:59.000Z", want: " as of Nov 20, 2026" },
        { name: "no date when the table carries none", dataAsOf: null, want: "" },
        { name: "no date when the value is not a time", dataAsOf: "soon", want: "" },
    ] satisfies { name: string; dataAsOf: string | null; want: string }[])("$name", ({ dataAsOf, want }) => {
        expect(asOfDataDate(dataAsOf)).toBe(want);
    });
});
