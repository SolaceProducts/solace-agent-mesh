// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { ModelPricing } from "@/api/models/types";

import { EMPTY_PRICING_FORM, formatRateForInput, type PricingFormValues } from "./modelPricing";

const DATA_DATE = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });

export function asOfDataDate(dataAsOf: string | null): string {
    const collected = dataAsOf ? new Date(dataAsOf) : null;
    return collected && !Number.isNaN(collected.getTime()) ? ` as of ${DATA_DATE.format(collected)}` : "";
}

export type SuggestionState = "none" | "filled" | "offered";

export function pricingFormFromCatalog(pricing: ModelPricing, offersCacheRates: boolean): PricingFormValues {
    const breakOut = offersCacheRates && pricing.cacheRead != null && pricing.cacheWrite != null;
    return {
        input: formatRateForInput(pricing.input ?? ""),
        output: formatRateForInput(pricing.output ?? ""),
        cacheRead: breakOut ? formatRateForInput(pricing.cacheRead ?? "") : "",
        cacheWrite: breakOut ? formatRateForInput(pricing.cacheWrite ?? "") : "",
        breakOutCacheRates: breakOut,
    };
}

function rateOf(text: string | undefined): number | null {
    const trimmed = (text ?? "").trim();
    if (trimmed === "") return null;
    const value = Number(trimmed);
    return Number.isFinite(value) ? value : null;
}

function sameRequiredRates(left: PricingFormValues, right: PricingFormValues): boolean {
    return rateOf(left.input) === rateOf(right.input) && rateOf(left.output) === rateOf(right.output);
}

function cacheRatesOf(form: PricingFormValues): [number | null, number | null] {
    return form.breakOutCacheRates ? [rateOf(form.cacheRead), rateOf(form.cacheWrite)] : [null, null];
}

export function samePricingForm(a: PricingFormValues | undefined, b: PricingFormValues | undefined): boolean {
    const left = a ?? EMPTY_PRICING_FORM;
    const right = b ?? EMPTY_PRICING_FORM;
    if (!sameRequiredRates(left, right)) return false;
    const [leftRead, leftWrite] = cacheRatesOf(left);
    const [rightRead, rightWrite] = cacheRatesOf(right);
    return leftRead === rightRead && leftWrite === rightWrite;
}

export function matchesCatalogPricing(current: PricingFormValues | undefined, catalog: PricingFormValues): boolean {
    if (!catalog.breakOutCacheRates) return sameRequiredRates(current ?? EMPTY_PRICING_FORM, catalog);
    return samePricingForm(current, catalog);
}

export function decidePricingSuggestion(current: PricingFormValues | undefined, catalog: PricingFormValues, lastFilled: PricingFormValues | null): SuggestionState {
    if (lastFilled !== null && samePricingForm(current, lastFilled)) return "filled";
    return matchesCatalogPricing(current, catalog) ? "none" : "offered";
}

export interface PricingDecision {
    state: SuggestionState;
    lastFilled: PricingFormValues | null;
    write: PricingFormValues | null;
}

export function shownPricingState(decided: PricingDecision, current: PricingFormValues | undefined, catalog: PricingFormValues | null): SuggestionState {
    if (catalog === null) return decided.state;
    const holdsTheFill = decided.state === "filled" && decided.lastFilled !== null && samePricingForm(current, decided.lastFilled);
    if (holdsTheFill) return "filled";
    return matchesCatalogPricing(current, catalog) ? "none" : "offered";
}

export function decidePricing(current: PricingFormValues | undefined, catalog: PricingFormValues | null, lastFilled: PricingFormValues | null, modelChanged = false): PricingDecision {
    if (catalog === null) {
        const holdsLastFill = lastFilled !== null && samePricingForm(current, lastFilled);
        return { state: "none", lastFilled: holdsLastFill ? null : lastFilled, write: holdsLastFill ? EMPTY_PRICING_FORM : null };
    }
    const state = modelChanged ? "filled" : decidePricingSuggestion(current, catalog, lastFilled);
    if (state !== "filled") return { state, lastFilled, write: null };
    return { state, lastFilled: catalog, write: samePricingForm(current, catalog) ? null : catalog };
}

export function applyCatalogPricing(current: PricingFormValues | undefined, catalog: PricingFormValues): PricingFormValues {
    if (catalog.breakOutCacheRates) return catalog;
    const form = current ?? EMPTY_PRICING_FORM;
    return { ...catalog, cacheRead: form.cacheRead, cacheWrite: form.cacheWrite, breakOutCacheRates: form.breakOutCacheRates };
}

export function applyPricing(current: PricingFormValues | undefined, catalog: PricingFormValues): PricingDecision {
    const applied = applyCatalogPricing(current, catalog);
    return { state: "none", lastFilled: applied, write: applied };
}

export function maxInputTokensOf(text: string | undefined): number | null {
    const trimmed = (text ?? "").trim();
    if (trimmed === "") return null;
    const value = Number(trimmed);
    return Number.isFinite(value) && value >= 1 ? Math.floor(value) : null;
}

export interface TokensDecision {
    state: Exclude<SuggestionState, "offered">;
    lastFilled: number | null;
    write: string | null;
}

export function shownTokensState(decided: TokensDecision, current: string | undefined): TokensDecision["state"] {
    return decided.state === "filled" && maxInputTokensOf(current) === decided.lastFilled ? "filled" : "none";
}

export function decideTokens(current: string | undefined, catalog: number | null, lastFilled: number | null, modelChanged = false): TokensDecision {
    const value = maxInputTokensOf(current);
    if (catalog === null) {
        const holdsLastFill = lastFilled !== null && value === lastFilled;
        return { state: "none", lastFilled: holdsLastFill ? null : lastFilled, write: holdsLastFill ? "" : null };
    }
    const fills = modelChanged || value === null || (lastFilled !== null && value === lastFilled);
    if (!fills) return { state: "none", lastFilled, write: null };
    return { state: "filled", lastFilled: catalog, write: value === catalog ? null : String(catalog) };
}
