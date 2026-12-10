// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { ReactNode } from "react";

import { SolaceIcon } from "@/common/SolaceIcon";

import { Button } from "@/ui/button";

import { SignInBackground } from "./SignInBackground";

interface WelcomeSignInCardProps {
    title: string;
    subtitle?: ReactNode;
    buttonText: string;
    onButtonClick: () => void;
    buttonDisabled?: boolean;
}

function WelcomeSignInCard({ title, subtitle, buttonText, onButtonClick, buttonDisabled }: Readonly<WelcomeSignInCardProps>) {
    return (
        <div className="relative flex h-screen w-screen items-center justify-center overflow-hidden bg-linear-to-b from-(--background-w10) to-(--primary-w10) px-4">
            <SignInBackground />
            <div className="relative flex w-md max-w-full flex-col gap-4 rounded-sm bg-(--background-w10) p-6 shadow-sm shadow-(color:--secondary-w40)">
                <SolaceIcon className="mb-2 h-14 w-auto self-start" />
                <h1 className="text-xl leading-normal font-medium text-(--primary-text-wMain)">{title}</h1>
                {subtitle ? <p className="text-sm text-(--secondary-text-wMain)">{subtitle}</p> : null}
                <div className="flex flex-col pt-2">
                    <Button testid="welcome-sign-in-button" variant="default" size="sm" disabled={buttonDisabled} onClick={onButtonClick}>
                        {buttonText}
                    </Button>
                </div>
            </div>
        </div>
    );
}

export { WelcomeSignInCard };
