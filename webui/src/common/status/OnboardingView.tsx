// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { ExternalLink } from "lucide-react";
import type { ReactElement, ReactNode } from "react";

import { Button } from "@/ui";
import { cn } from "@/utils";

interface ActionButton {
    text: string;
    onClick?: () => void;
    icon?: ReactElement | null;
}

interface OnboardingViewProps {
    title: string;
    description: ReactNode;
    learnMoreText?: string;
    learnMoreHref?: string;
    image?: ReactElement;
    className?: string;
    actionButton?: ActionButton;
}

function OnboardingView({ title, description, learnMoreText, learnMoreHref = "#", image, className, actionButton }: OnboardingViewProps) {
    return (
        <div className={cn("flex h-full justify-center overflow-auto p-12", className)}>
            <div className={cn("my-auto flex max-w-6xl gap-12", image && "w-full items-center")}>
                <div className={cn("flex flex-col justify-center", image ? "max-w-md" : "max-w-2xl flex-1 items-center text-center")}>
                    <h2 className="mb-4 text-xl font-semibold">{title}</h2>
                    <div className="mb-6 flex flex-col gap-4 text-sm text-(--secondary-text-wMain)">{description}</div>

                    {actionButton && (
                        <div className={cn("mb-2 flex gap-3", !image && "flex-col items-center")}>
                            <Button onClick={actionButton.onClick}>
                                {actionButton.icon === null ? null : (actionButton.icon ?? <span className="mr-2">+</span>)}
                                {actionButton.text}
                            </Button>
                        </div>
                    )}

                    {learnMoreText && (
                        <Button variant="link" onClick={() => window.open(learnMoreHref, "_blank")} className="w-fit p-0!">
                            {learnMoreText}
                            <ExternalLink size={14} />
                        </Button>
                    )}
                </div>

                {image && <div className="flex flex-1 items-center justify-center">{image}</div>}
            </div>
        </div>
    );
}

export { OnboardingView };
