// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { RouteObject } from "react-router-dom";

import type { NavItemContribution } from "@/types/nav";

export interface WithheldExtension {
    routes?: RouteObject[];
    useNavItems?: () => readonly NavItemContribution[];
}

export interface WithheldExtensionModule {
    extension?: WithheldExtension;
}

export function collectExtensions(modules: Readonly<Record<string, WithheldExtensionModule>>): WithheldExtension[] {
    return Object.keys(modules)
        .sort((a, b) => a.localeCompare(b))
        .flatMap(path => {
            const { extension } = modules[path];
            return extension ? [extension] : [];
        });
}

const withheldExtensions = collectExtensions(import.meta.glob<WithheldExtensionModule>("../withheld/*/extension.{ts,tsx}", { eager: true }));

if (import.meta.hot) import.meta.hot.accept(() => globalThis.location.reload());

export const withheldRoutes: RouteObject[] = withheldExtensions.flatMap(extension => extension.routes ?? []);

const navContributors = withheldExtensions.flatMap(extension => (extension.useNavItems ? [extension.useNavItems] : []));

export function useWithheldNavItems(): NavItemContribution[] {
    const contributions: NavItemContribution[] = [];
    for (const contributeNavItems of navContributors) {
        contributions.push(...contributeNavItems());
    }
    return contributions;
}
