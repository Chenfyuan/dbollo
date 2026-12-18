package io.github.chenfyuan.dbollo.spring.internal;

import org.apache.commons.logging.Log;
import org.apache.commons.logging.LogFactory;
import org.springframework.beans.BeansException;
import org.springframework.beans.TypeConverter;
import org.springframework.beans.factory.BeanFactory;
import org.springframework.beans.factory.BeanFactoryAware;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.beans.factory.config.BeanExpressionContext;
import org.springframework.beans.factory.config.BeanExpressionResolver;
import org.springframework.beans.factory.config.BeanPostProcessor;
import org.springframework.beans.factory.config.ConfigurableListableBeanFactory;
import org.springframework.core.MethodParameter;
import org.springframework.core.annotation.AnnotatedElementUtils;
import org.springframework.core.Ordered;
import org.springframework.core.PriorityOrdered;
import org.springframework.util.ClassUtils;
import org.springframework.util.ReflectionUtils;

import java.lang.ref.WeakReference;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;

/**
 * Remembers every {@code @Value} field and setter that uses a placeholder, and injects it again when the key
 * behind the placeholder changes. Constructor parameters cannot be updated and are left alone.
 */
public class ValueRefresher implements BeanPostProcessor, BeanFactoryAware, PriorityOrdered {

    private static final Log log = LogFactory.getLog(ValueRefresher.class);

    private final Map<String, List<Target>> byKey = new ConcurrentHashMap<>();
    private ConfigurableListableBeanFactory beanFactory;

    @Override
    public void setBeanFactory(BeanFactory beanFactory) throws BeansException {
        this.beanFactory = (ConfigurableListableBeanFactory) beanFactory;
    }

    @Override
    public int getOrder() {
        return Ordered.LOWEST_PRECEDENCE;
    }

    @Override
    public Object postProcessBeforeInitialization(Object bean, String beanName) throws BeansException {
        Class<?> type = ClassUtils.getUserClass(bean);
        if (type.getName().startsWith("org.springframework.")) {
            return bean;
        }
        ReflectionUtils.doWithFields(type, f -> {
            if (Modifier.isStatic(f.getModifiers())) {
                return;
            }
            Value v = AnnotatedElementUtils.findMergedAnnotation(f, Value.class);
            if (v != null) {
                register(new Target(new WeakReference<>(bean), beanName, f, null, v.value()));
            }
        });
        ReflectionUtils.doWithMethods(type, m -> {
            if (Modifier.isStatic(m.getModifiers()) || m.getParameterCount() != 1 || m.isBridge()) {
                return;
            }
            Value v = AnnotatedElementUtils.findMergedAnnotation(m, Value.class);
            if (v != null) {
                register(new Target(new WeakReference<>(bean), beanName, null, m, v.value()));
            }
        });
        return bean;
    }

    private void register(Target t) {
        for (String key : Placeholders.keys(t.expression)) {
            byKey.computeIfAbsent(key, k -> new CopyOnWriteArrayList<>()).add(t);
        }
    }

    /** Re-injects everything that uses one of the keys. */
    public void refresh(Collection<String> changedKeys) {
        Set<Target> targets = new LinkedHashSet<>();
        for (String key : changedKeys) {
            List<Target> list = byKey.get(key);
            if (list != null) {
                list.removeIf(t -> t.bean.get() == null);
                targets.addAll(list);
            }
        }
        for (Target t : targets) {
            Object bean = t.bean.get();
            if (bean == null) {
                continue;
            }
            try {
                inject(bean, t);
            } catch (RuntimeException | ReflectiveOperationException e) {
                log.error("Dbollo could not update @Value(\"" + t.expression + "\") on bean '" + t.beanName + "'", e);
            }
        }
    }

    /** Number of tracked injection points, for diagnostics. */
    public int trackedKeys() {
        return byKey.size();
    }

    private void inject(Object bean, Target t) throws ReflectiveOperationException {
        Object value = beanFactory.resolveEmbeddedValue(t.expression);
        BeanExpressionResolver resolver = beanFactory.getBeanExpressionResolver();
        if (resolver != null && value instanceof String s) {
            value = resolver.evaluate(s, new BeanExpressionContext(beanFactory, null));
        }
        TypeConverter converter = beanFactory.getTypeConverter();
        if (t.field != null) {
            Object converted = converter.convertIfNecessary(value, t.field.getType(), t.field);
            ReflectionUtils.makeAccessible(t.field);
            t.field.set(bean, converted);
        } else {
            MethodParameter param = new MethodParameter(t.method, 0);
            Object converted = converter.convertIfNecessary(value, t.method.getParameterTypes()[0], param);
            ReflectionUtils.makeAccessible(t.method);
            t.method.invoke(bean, converted);
        }
        if (log.isDebugEnabled()) {
            log.debug("Dbollo updated @Value(\"" + t.expression + "\") on bean '" + t.beanName + "'");
        }
    }

    private record Target(WeakReference<Object> bean, String beanName, Field field, Method method, String expression) {
    }

    /** Extracts the keys used by {@code ${...}} placeholders, defaults and nesting included. */
    static final class Placeholders {

        private Placeholders() {
        }

        static Set<String> keys(String expression) {
            Set<String> out = new LinkedHashSet<>();
            collect(expression, out);
            return out;
        }

        private static void collect(String s, Set<String> out) {
            int i = 0;
            while ((i = s.indexOf("${", i)) >= 0) {
                int end = matchingEnd(s, i + 2);
                if (end < 0) {
                    return;
                }
                String inner = s.substring(i + 2, end);
                int sep = topLevelColon(inner);
                String key = sep < 0 ? inner : inner.substring(0, sep);
                if (key.contains("${")) {
                    collect(key, out);
                } else if (!key.isBlank()) {
                    out.add(key.trim());
                }
                if (sep >= 0) {
                    collect(inner.substring(sep + 1), out);
                }
                i = end + 1;
            }
        }

        private static int matchingEnd(String s, int from) {
            int depth = 1;
            for (int i = from; i < s.length(); i++) {
                if (s.startsWith("${", i)) {
                    depth++;
                    i++;
                } else if (s.charAt(i) == '}' && --depth == 0) {
                    return i;
                }
            }
            return -1;
        }

        private static int topLevelColon(String s) {
            int depth = 0;
            for (int i = 0; i < s.length(); i++) {
                if (s.startsWith("${", i)) {
                    depth++;
                    i++;
                } else if (s.charAt(i) == '}') {
                    depth--;
                } else if (s.charAt(i) == ':' && depth == 0) {
                    return i;
                }
            }
            return -1;
        }
    }

    static List<String> keysOf(String expression) {
        return new ArrayList<>(Placeholders.keys(expression));
    }
}
