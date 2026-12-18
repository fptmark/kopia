import React from "react";
import { TextInput } from "./Form";

/** The text filter that goes in a toolbar group. */
export function SearchBox({ value, onChange, placeholder = "Filter", label = "Filter", ...rest }) {
  return (
    <TextInput
      type="search"
      size="sm"
      className="nx-search"
      placeholder={placeholder}
      aria-label={label}
      value={value}
      onChange={(v) => onChange(v)}
      {...rest}
    />
  );
}
