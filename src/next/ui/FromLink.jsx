import React from "react";
import { Link } from "react-router";

/** A plain link. The breadcrumb trail follows navigation by itself, so no link needs to hand it on. */
export function FromLink(props) {
  return <Link {...props} />;
}
