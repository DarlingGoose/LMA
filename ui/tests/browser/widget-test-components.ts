import { defineComponent, h, type App } from "vue";
import WidgetShell from "../../app/components/widgets/WidgetShell.vue";
import WidgetStatus from "../../app/components/widgets/WidgetStatus.vue";

const TestButton = defineComponent({
  inheritAttrs: false,

  props: {
    label: String,
    icon: String,
    color: String,
    variant: String,
    size: String,
    loading: Boolean,
    disabled: Boolean,
    type: {
      type: String,
      default: "button",
    },
  },

  setup(props, { attrs, slots }) {
    return () =>
      h(
        "button",
        {
          ...attrs,
          type: props.type,
          disabled: props.disabled || props.loading,
          "aria-busy": props.loading || undefined,
        },
        slots.default?.() ?? props.label,
      );
  },
});

const TestIcon = defineComponent({
  props: {
    name: String,
  },

  setup() {
    return () =>
      h("span", {
        "aria-hidden": "true",
      });
  },
});

const TestBadge = defineComponent({
  props: {
    color: String,
    variant: String,
    size: String,
  },

  setup(_, { slots }) {
    return () => h("span", slots.default?.());
  },
});

const TestAlert = defineComponent({
  props: {
    title: String,
    description: String,
    color: String,
    variant: String,
    icon: String,
  },

  setup(props) {
    return () =>
      h("div", { role: "alert" }, [
        h("strong", props.title),
        h("p", props.description),
      ]);
  },
});

export function registerWidgetTestComponents(app: App): App {
  app.component("WidgetsWidgetShell", WidgetShell);
  app.component("UButton", TestButton);
  app.component("UIcon", TestIcon);
  app.component("UBadge", TestBadge);
  app.component("UAlert", TestAlert);
  app.component("WidgetsWidgetStatus", WidgetStatus);
  return app;
}
