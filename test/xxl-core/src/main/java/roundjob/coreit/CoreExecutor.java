package roundjob.coreit;

import com.xxl.job.core.context.XxlJobHelper;
import com.xxl.job.core.executor.impl.XxlJobSimpleExecutor;
import com.xxl.job.core.handler.annotation.XxlJob;

import java.util.List;

/**
 * Thin official-core executor used only by the RoundJob integration test.
 * Job logic is original. Protocol handling stays inside xxl-job-core.
 */
public final class CoreExecutor {

    public static void main(String[] args) {
        XxlJobSimpleExecutor executor = new XxlJobSimpleExecutor();
        executor.setAdminAddresses(env("XXL_ADMIN", "http://127.0.0.1:8080/xxl-job-admin"));
        executor.setAppname(env("XXL_APP", "core-executor"));
        executor.setAccessToken(env("XXL_TOKEN", "roundjob-dev-token"));
        executor.setPort(Integer.parseInt(env("XXL_PORT", "9999")));
        executor.setLogPath(env("XXL_LOG_PATH", "/tmp/xxl-job/jobhandler"));
        executor.setLogRetentionDays(3);
        String ip = env("XXL_IP", "");
        if (!ip.isEmpty()) {
            executor.setIp(ip);
        }
        String address = env("XXL_ADDRESS", "");
        if (!address.isEmpty()) {
            executor.setAddress(address);
        }
        executor.setXxlJobBeanList(List.<Object>of(new Handlers()));

        Runtime.getRuntime().addShutdownHook(new Thread(executor::destroy, "roundjob-core-it-shutdown"));
        try {
            executor.start();
            Thread.currentThread().join();
        } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
        }
    }

    private static String env(String key, String fallback) {
        String value = System.getenv(key);
        if (value == null || value.isBlank()) {
            return fallback;
        }
        return value.trim();
    }

    /** Handlers discovered by {@link XxlJobSimpleExecutor}. */
    public static final class Handlers {

        @XxlJob("demoJobHandler")
        public void demoJobHandler() throws Exception {
            String param = XxlJobHelper.getJobParam();
            XxlJobHelper.log("roundjob-core-it param={}", param);
            if ("fail".equals(param)) {
                XxlJobHelper.handleFail("intentional failure");
                return;
            }
            if ("sleep".equals(param)) {
                XxlJobHelper.log("roundjob-core-it sleeping");
                Thread.sleep(30_000L);
            }
            XxlJobHelper.handleSuccess("core-it ok");
        }
    }
}
