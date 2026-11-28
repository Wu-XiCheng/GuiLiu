package com.guiliu.share;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Intent;
import android.content.SharedPreferences;
import android.graphics.Color;
import android.net.Uri;
import android.os.Bundle;
import android.text.InputType;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import org.json.JSONObject;

public final class ShareActivity extends Activity {
    private static final String PORTAL = "/phone/";
    private static final String PREFS = "guiliu_share";
    private SharedPreferences preferences;
    private WebView browser;
    private String server;
    private String pendingShare;
    private boolean portalReady;

    @Override
    public void onCreate(Bundle state) {
        super.onCreate(state);
        preferences = getSharedPreferences(PREFS, MODE_PRIVATE);
        server = preferences.getString("server", "");
        handleIntent(getIntent());
        if (browser == null) {
            if (server.isEmpty()) showConnection();
            else showPortal(server);
        }
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        handleIntent(intent);
    }

    private void handleIntent(Intent intent) {
        if (intent == null) return;
        if (Intent.ACTION_SEND.equals(intent.getAction())) {
            CharSequence shared = intent.getCharSequenceExtra(Intent.EXTRA_TEXT);
            if (shared != null) {
                String text = shared.toString();
                pendingShare = text.substring(0, Math.min(text.length(), 16384));
                deliverShare();
            }
        } else if (Intent.ACTION_VIEW.equals(intent.getAction()) && intent.getData() != null) {
            String address = validPortal(intent.getData().getQueryParameter("url"));
            if (address != null) {
                new AlertDialog.Builder(this).setTitle("连接归流")
                        .setMessage(Uri.parse(address).getEncodedAuthority())
                        .setNegativeButton("取消", null)
                        .setPositiveButton("打开配对页", (dialog, choice) -> connect(address))
                        .show();
            }
        }
    }

    private static String validPortal(String value) {
        if (value == null) return null;
        Uri uri = Uri.parse(value.trim());
        if (!"http".equals(uri.getScheme()) || !PORTAL.equals(uri.getEncodedPath()) || uri.getQuery() != null ||
                uri.getPort() < 1024 || uri.getPort() > 65535 || uri.getUserInfo() != null) return null;
        String host = uri.getHost();
        if (host == null || !host.matches("[0-9]{1,3}(\\.[0-9]{1,3}){3}")) return null;
        String[] octets = host.split("\\.");
        for (String octet : octets) {
            if (Integer.parseInt(octet) > 255 || (octet.length() > 1 && octet.startsWith("0"))) return null;
        }
        int first = Integer.parseInt(octets[0]);
        int second = Integer.parseInt(octets[1]);
        boolean privateAddress = first == 10 || (first == 172 && second >= 16 && second <= 31) ||
                (first == 192 && second == 168) || (first == 169 && second == 254) ||
                (first == 100 && second >= 64 && second <= 127);
        if (!privateAddress) return null;
        String fragment = uri.getEncodedFragment();
        if (fragment != null && !fragment.matches("pair=[A-Za-z0-9_-]{22}")) return null;
        String base = "http://" + host + ":" + uri.getPort() + PORTAL;
        return fragment == null ? base : base + "#" + fragment;
    }

    private void connect(String address) {
        String clean = validPortal(address);
        if (clean == null) return;
        server = clean.split("#", 2)[0];
        preferences.edit().putString("server", server).apply();
        showPortal(clean);
    }

    private int dp(int value) {
        return Math.round(value * getResources().getDisplayMetrics().density);
    }

    private LinearLayout column(int padding) {
        LinearLayout layout = new LinearLayout(this);
        layout.setOrientation(LinearLayout.VERTICAL);
        int space = dp(padding);
        layout.setPadding(space, space, space, space);
        layout.setOnApplyWindowInsetsListener((view, insets) -> {
            view.setPadding(space + insets.getSystemWindowInsetLeft(),
                    space + insets.getSystemWindowInsetTop(),
                    space + insets.getSystemWindowInsetRight(),
                    space + insets.getSystemWindowInsetBottom());
            return insets.consumeSystemWindowInsets();
        });
        layout.setBackgroundColor(Color.rgb(237, 243, 245));
        return layout;
    }

    private void disposePortal() {
        if (browser != null) {
            android.view.ViewGroup parent = (android.view.ViewGroup) browser.getParent();
            if (parent != null) parent.removeView(browser);
            browser.destroy();
            browser = null;
        }
        portalReady = false;
    }

    private void showConnection() {
        disposePortal();
        LinearLayout layout = column(20);
        TextView title = new TextView(this);
        title.setText("连接归流");
        title.setTextSize(24);
        layout.addView(title);
        TextView info = new TextView(this);
        info.setText("用手机扫描电脑上的配对码，打开网页后选择「在 Android 投递助手中配对」。也可以在下方粘贴配对链接。");
        layout.addView(info);
        EditText address = new EditText(this);
        address.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        address.setSingleLine(true);
        address.setHint("粘贴电脑的配对链接");
        address.setText(server);
        layout.addView(address);
        Button open = new Button(this);
        open.setText("打开配对页");
        open.setOnClickListener(v -> {
            String value = address.getText().toString();
            if (validPortal(value) == null) address.setError("请输入局域网内的归流配对链接");
            else connect(value);
        });
        layout.addView(open);
        ScrollView scroll = new ScrollView(this);
        scroll.addView(layout);
        setContentView(scroll);
    }

    private void showPortal(String address) {
        // Keep the JavaScript environment on the selected computer's own phone page.
        disposePortal();
        LinearLayout layout = column(0);
        Button change = new Button(this);
        change.setText("更换连接");
        change.setOnClickListener(v -> showConnection());
        layout.addView(change);
        browser = new WebView(this);
        browser.getSettings().setJavaScriptEnabled(true);
        browser.getSettings().setDomStorageEnabled(true);
        browser.getSettings().setAllowFileAccess(false);
        browser.getSettings().setAllowContentAccess(false);
        browser.getSettings().setUserAgentString(browser.getSettings().getUserAgentString() + " GuiLiuShare/1");
        final String connectedServer = server;
        final String origin = "http://" + Uri.parse(connectedServer).getEncodedAuthority();
        browser.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
                return !connectedServer.equals(validBase(request.getUrl()));
            }

            @Override
            public boolean shouldOverrideUrlLoading(WebView view, String url) {
                return !connectedServer.equals(validBase(Uri.parse(url)));
            }

            @Override
            public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest request) {
                Uri url = request.getUrl();
                String base = url.getScheme() + "://" + url.getEncodedAuthority();
                if (origin.equals(base) &&
                        url.getEncodedPath() != null && url.getEncodedPath().startsWith(PORTAL)) return null;
                return new WebResourceResponse("text/plain", "utf-8", null);
            }

            @Override
            public void onPageFinished(WebView view, String url) {
                if (view != browser || !connectedServer.equals(validBase(Uri.parse(url)))) return;
                portalReady = true;
                deliverShare();
            }
        });
        layout.addView(browser, new LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 0, 1));
        setContentView(layout);
        browser.loadUrl(address);
    }

    private static String validBase(Uri url) {
        String value = validPortal(url.toString());
        return value == null ? "" : value.split("#", 2)[0];
    }

    private void deliverShare() {
        if (!portalReady || browser == null || pendingShare == null) return;
        String value = pendingShare;
        browser.evaluateJavascript(
                "typeof window.guiliuReceiveShare === 'function' && (window.guiliuReceiveShare(" + JSONObject.quote(value) + "), true)",
                delivered -> {
                    if ("true".equals(delivered) && value.equals(pendingShare)) pendingShare = null;
                });
    }

    @Override
    protected void onDestroy() {
        disposePortal();
        super.onDestroy();
    }
}
