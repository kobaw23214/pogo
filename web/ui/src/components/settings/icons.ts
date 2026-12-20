/**
 * The line icons of the configuration pages (ui-details 38). Each is the
 * family's drawing (../icons/lineIcons.ts) under the name these pages use, at
 * a size given as a number: 16 unless said otherwise. They take the text
 * colour and are decoration: the control they sit in carries the name.
 */
import { h, type Component, type FunctionalComponent } from "vue";
import { Check, ChevronDown, ChevronRight, ChevronUp, Close, Edit, Globe, Link, More, Plus, Terminal, Warning } from "@/components/icons/lineIcons";

type Icon = FunctionalComponent<{ size?: number }>;

function sized(drawing: Component): Icon {
  const icon: Icon = (props) => h(drawing, { width: props.size ?? 16, height: props.size ?? 16 });
  icon.props = ["size"];
  return icon;
}

export const IconChevronRight = sized(ChevronRight);
export const IconChevronDown = sized(ChevronDown);
export const IconChevronUp = sized(ChevronUp);
export const IconPlus = sized(Plus);
export const IconCheck = sized(Check);
export const IconClose = sized(Close);
export const IconPencil = sized(Edit);
export const IconWarning = sized(Warning);
export const IconTerminal = sized(Terminal);
export const IconGlobe = sized(Globe);
export const IconLink = sized(Link);
export const IconDots = sized(More);
